package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

// mutateOp is one sequential Taskwarrior mutation step. Ops are executed one
// after another inside a single tea.Cmd so the single-flight gate covers the
// whole series (Taskwarrior's on-disk DB must never see concurrent writers).
type mutateOp func(ctx context.Context, tw task.Taskwarrior) error

// mutateMeta describes one mutation job: which task it changes, how to show
// the change on screen before Taskwarrior confirms it, and the follow-up work
// for handleMutateDone. It is a value snapshot: no *Model references.
type mutateMeta struct {
	// addr is the CLI address of the changed task (taskAddress: the UUID
	// whenever the task has one). It keys the pending marker and the blink,
	// which must survive the ID renumbering caused by earlier queued jobs.
	addr string
	// patch applies the change to the in-memory task so the row updates at
	// once (nil = nothing to show before the confirming reload).
	patch func(*task.Task)
	// blinkID starts a table-row blink when the change is shown (0 = none).
	// It is only the fallback target for tasks without a UUID; with addr set
	// the blink follows the task itself.
	blinkID int
	// detailBlink/detailField start a detail-view field blink instead.
	detailBlink bool
	detailField int
	// detailBlinkIfRecur blinks the detail recurrence field while the task
	// still has a Recur value after the patch, otherwise falls back to a row
	// blink on blinkID.
	detailBlinkIfRecur bool
	// undo is pushed onto the undo stack only after the mutations succeeded.
	undo *undoAction
	// selectNewTask selects the row created by an add-task commit once the
	// confirming reload has delivered it.
	selectNewTask bool
	// restoreInput re-opens the edit mode with the typed value when the
	// mutations failed, so the user does not lose their text. It runs in
	// Update (never inside the Cmd).
	restoreInput func(*Model)
}

// mutateDoneMsg reports the result of a mutation Cmd. err means the series
// stopped at a failing op; earlier ops of the same series may have applied.
type mutateDoneMsg struct {
	gen  int
	err  error
	meta mutateMeta
}

// mutateCmd runs ops sequentially. It does not export: the reload that
// confirms the change is owed to the queue as a whole and runs once after the
// last queued writer (see wantReload). It must not close over *Model.
func mutateCmd(parent context.Context, tw task.Taskwarrior, gen int, meta mutateMeta, ops []mutateOp) tea.Cmd {
	return func() tea.Msg {
		msg := mutateDoneMsg{gen: gen, meta: meta}
		for _, op := range ops {
			// Each op gets its own taskOperationTimeout: a series such as
			// tag-to-project must not fail its second step only because the
			// first one was slow.
			if err := runMutateOp(parent, tw, op); err != nil {
				msg.err = err
				return msg
			}
		}
		return msg
	}
}

func runMutateOp(parent context.Context, tw task.Taskwarrior, op mutateOp) error {
	ctx, cancel := context.WithTimeout(parent, taskOperationTimeout)
	defer cancel()
	return op(ctx, tw)
}

// scheduleMutateReload submits a mutation job. The change is shown at once
// (optimistic patch, pending marker, blink); the ops run when the writer gate
// is free and one export confirms the result after the queue has drained. It
// returns nil with a status message only when the queue is full.
func (m *Model) scheduleMutateReload(label string, meta mutateMeta, ops ...mutateOp) tea.Cmd {
	cmd, _ := m.submitMutation(label, meta, ops...)
	return cmd
}

// submitMutation is scheduleMutateReload for callers that must know whether
// the job was accepted.
func (m *Model) submitMutation(label string, meta mutateMeta, ops ...mutateOp) (tea.Cmd, bool) {
	uuid := m.uuidForAddress(meta.addr)
	job := taskJob{
		label: label,
		uuid:  uuid,
		kind:  taskFlightMutating,
		start: func(mm *Model, gen int) tea.Cmd {
			return mutateCmd(mm.taskContext, mm.taskwarriorClient(), gen, meta, ops)
		},
	}
	if meta.patch != nil && uuid != "" {
		job.patch = func(mm *Model) { mm.applyLocalPatch(uuid, meta.patch) }
	}
	if meta.selectNewTask {
		m.rememberTasksBeforeAdd()
	}
	cmd, ok := m.submitTaskJob(job)
	if !ok {
		if meta.restoreInput != nil {
			meta.restoreInput(m)
		}
		return nil, false
	}
	return tea.Batch(cmd, m.blinkForMutation(meta, uuid)), true
}

// blinkForMutation starts the visual confirmation for a just-submitted
// mutation: a detail-field blink in the detail view, otherwise a row blink.
func (m *Model) blinkForMutation(meta mutateMeta, uuid string) tea.Cmd {
	if meta.detailBlink {
		return m.startDetailBlink(meta.detailField)
	}
	if meta.detailBlinkIfRecur {
		if t := m.currentDetailTask(); t != nil && t.Recur != "" {
			return m.startDetailBlink(fieldRecur)
		}
	}
	if meta.blinkID == 0 {
		return nil
	}
	id := meta.blinkID
	if t := m.taskByUUID(uuid); t != nil {
		id = t.ID
	}
	return m.startBlink(id, false)
}

// doneOp marks addr done.
func doneOp(addr string) mutateOp {
	return func(ctx context.Context, tw task.Taskwarrior) error {
		if strings.HasPrefix(addr, "jira:") {
			return fmt.Errorf("Jira transitions must use the Jira source")
		}
		if policy := routeControl(addr, "d"); policy.route == routeBlocked {
			return fmt.Errorf("%s", policy.reason)
		}
		return tw.DoneContext(ctx, addr)
	}
}

// doneUndoForID snapshots the undo restore for marking task id done. The
// undo entry is pushed by handleMutateReloadDone only after success.
func (m *Model) doneUndoForID(id int) *undoAction {
	for _, tsk := range m.tasks {
		if tsk.ID == id {
			return &undoAction{
				label:    "done",
				restores: []undoRestore{{uuid: tsk.UUID, status: "pending"}},
			}
		}
	}
	return nil
}

// handleMutateDone applies a finished mutation job: push the undo entry on
// success, or surface the error and give the typed value back. The row itself
// was already updated when the job was submitted; the export owed to the
// queue confirms it (or, after a failure, puts the real state back).
func (m *Model) handleMutateDone(msg mutateDoneMsg) (tea.Model, tea.Cmd) {
	if !m.matchesTaskOpGen(msg.gen) || m.taskFlight != taskFlightMutating {
		return m, nil
	}
	label := m.taskFlightLabel
	m.endTaskFlight()
	m.finishTaskJob(msg.err)
	if msg.err != nil {
		// Undo stack is untouched on failure. Re-open the edit mode with the
		// typed value so nothing the user entered is lost, unless they have
		// moved on to another input in the meantime: that one must not be
		// replaced under their hands.
		if msg.meta.restoreInput != nil && !m.anyInputActive() {
			msg.meta.restoreInput(m)
		}
		// Not timed: the screen already showed this change as made, so the
		// failure must stay visible until the user has seen it.
		m.showError(msg.err)
		return m, nil
	}
	// Drop the in-flight label so it does not linger after success.
	if m.statusMsg == label {
		m.statusMsg = ""
	}
	if msg.meta.undo != nil {
		m.pushUndoAction(msg.meta.undo.label, msg.meta.undo.restores)
	}
	m.wantReload(reloadMeta{quiet: true})
	return m, nil
}

// rememberTasksBeforeAdd snapshots the known task UUIDs ahead of an add-task
// commit. Several adds queued in a row share the first snapshot, so the
// reload after the last one still finds a new row.
func (m *Model) rememberTasksBeforeAdd() {
	if m.addedSelect != nil {
		return
	}
	m.addedSelect = make(map[string]struct{}, len(m.tasks))
	for _, tsk := range m.tasks {
		m.addedSelect[tsk.UUID] = struct{}{}
	}
}

// selectAddedTask moves the cursor to the task added since
// rememberTasksBeforeAdd and blinks it. It runs after every applied reload
// and is a no-op unless an add is waiting for its row. UUIDs are compared
// (not numeric IDs): other queued jobs may have renumbered the list. With
// several new rows the most recently entered one wins.
func (m *Model) selectAddedTask() tea.Cmd {
	if m.addedSelect == nil {
		return nil
	}
	known := m.addedSelect
	m.addedSelect = nil
	row := -1
	for i, tsk := range m.tasks {
		if _, ok := known[tsk.UUID]; !ok && (row < 0 || tsk.Entry > m.tasks[row].Entry) {
			row = i
		}
	}
	m.updateTableHeight()
	if row < 0 {
		return nil
	}
	newID := m.tasks[row].ID
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(row)
	m.tbl.SetColumnCursor(7) // Description column
	m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
	if m.showUltra {
		m.ultraFocusedID = newID
		m.selectTaskByID(newID)
		m.ultraFocusedID = 0
	}
	return m.startBlink(newID, false)
}
