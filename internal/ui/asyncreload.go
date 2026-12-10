package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

type reloadReason int

const (
	reloadReasonPlain reloadReason = iota
	reloadReasonShell
	reloadReasonEdit
	reloadReasonAuto
	reloadReasonFilter
)

// reloadSnapshot is a value copy of everything taskReloadCmd needs so the
// Cmd never closes over *Model (see docs/async-task-commands.md).
type reloadSnapshot struct {
	filters         []string
	ultraFilterIDs  []int
	completedWindow time.Duration
}

// CompletedWindowLabel renders a completed-task display window compactly
// (1d, 4h, 1h); the zero window renders as "off". Any other duration falls
// back to Go's formatting so the label never lies about the window.
func CompletedWindowLabel(window time.Duration) string {
	switch window {
	case 0:
		return "off"
	case time.Hour:
		return "1h"
	case 4 * time.Hour:
		return "4h"
	case 24 * time.Hour:
		return "1d"
	}
	return window.String()
}

// reloadMeta carries follow-up UI work for handleTaskReloadDone after an
// async export finishes.
type reloadMeta struct {
	reason      reloadReason
	selectedID  int
	editID      int
	shellResult task.RunResult
	shellErr    error
	// restoreFilters/prevFilters restore the previous filter when the export
	// rejects a newly applied filter expression (see handleFilterMode).
	restoreFilters bool
	prevFilters    []string
	// quiet suppresses the "Reloading…" status for exports the user did not
	// ask for: the one that confirms finished writes.
	quiet bool
	// autoRefreshGen snapshots the auto-refresh generation at schedule time
	// for reloadReasonAuto so a stale reload never reschedules the loop
	// after Z enabled/advanced it mid-flight.
	autoRefreshGen int
}

type taskReloadDoneMsg struct {
	gen  int
	data reloadData
	err  error
	meta reloadMeta
}

// taskReloadCmd exports tasks using snapshotted filters. It must not close
// over *Model.
func taskReloadCmd(parent context.Context, tw task.Taskwarrior, snap reloadSnapshot, gen int, meta reloadMeta) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, taskOperationTimeout)
		defer cancel()
		data, err := exportReloadData(ctx, tw, snap)
		return taskReloadDoneMsg{gen: gen, data: data, err: err, meta: meta}
	}
}

func exportReloadData(ctx context.Context, tw task.Taskwarrior, snap reloadSnapshot) (reloadData, error) {
	filters := append(append([]string(nil), snap.filters...), statusFilter(snap.completedWindow))
	tasks, err := tw.Export(ctx, filters...)
	if err != nil {
		return reloadData{}, err
	}
	tw.SortTasks(tasks)
	return reloadData{
		tasks:          tasks,
		ultraFilterIDs: snap.ultraFilterIDs,
	}, nil
}

// statusFilter returns the status constraint added to every export. With a
// zero window it is the plain pending filter. With a completed-task display
// window it expands to a pending OR completed-within-window group so finished
// tasks appear alongside the pending ones.
func statusFilter(completedWindow time.Duration) string {
	if completedWindow <= 0 {
		return "status:pending"
	}
	cutoff := time.Now().Add(-completedWindow)
	return fmt.Sprintf("(status:pending or (status:completed and end.after:%s))",
		cutoff.Format("2006-01-02T15:04:05"))
}

// wantReload records that an export is owed and what should follow it. Only
// one reload is ever owed; a request with follow-up work (shell output, edit
// blink, filter rollback) replaces a plain one, never the other way round.
// The output of an owed shell reload that is being replaced is shown now, so
// two `:` commands in a row cannot lose the first one's output.
func (m *Model) wantReload(meta reloadMeta) {
	if m.reloadWanted {
		old := m.reloadWantedMeta
		plain := meta.reason == reloadReasonPlain || meta.reason == reloadReasonAuto
		oldPlain := old.reason == reloadReasonPlain || old.reason == reloadReasonAuto
		if plain && !oldPlain {
			return
		}
		if old.reason == reloadReasonShell && !plain {
			_, _ = m.finishShellReload(old)
		}
	}
	m.reloadWanted = true
	m.reloadWantedMeta = meta
}

// startWantedReload runs the owed export when no writer holds the gate. It
// returns nil while writers are running or queued; drainTaskJobs calls it
// again once they are done.
func (m *Model) startWantedReload() tea.Cmd {
	if !m.reloadWanted || m.unwrittenChanges() > 0 || m.taskFlight == taskFlightReloading {
		return nil
	}
	meta := m.reloadWantedMeta
	label := "Reloading…"
	if meta.quiet {
		// The export that confirms a write must not replace the status line
		// the write itself left behind ("Deleted task", an error, ...).
		label = ""
	}
	if !m.beginTaskFlight(taskFlightReloading, label) {
		return nil
	}
	m.reloadWanted = false
	m.reloadWantedMeta = reloadMeta{}
	m.initTaskContext()
	if meta.reason == reloadReasonAuto {
		meta.autoRefreshGen = m.autoRefreshGen
	}
	m.reloadInFlightMeta = meta
	return taskReloadCmd(m.taskContext, m.taskwarriorClient(), m.captureReloadSnapshot(), m.taskOpGen, meta)
}

// scheduleTaskReload requests an export and starts it when the gate allows.
// It never rejects: behind running or queued writers the reload is deferred
// until they finish (one export covers all of them), and a reload that is
// already running is cancelled and replaced so the newest request (for
// example a changed filter) wins. Auto-refresh does not replace a running
// reload; the data it wanted is already on its way.
func (m *Model) scheduleTaskReload(meta reloadMeta) tea.Cmd {
	if m.taskFlight == taskFlightReloading {
		if meta.reason == reloadReasonAuto {
			return nil
		}
		m.supersedeReload()
	}
	m.wantReload(meta)
	return m.startWantedReload()
}

func (m *Model) handleTaskReloadDone(msg taskReloadDoneMsg) (tea.Model, tea.Cmd) {
	if !m.matchesTaskOpGen(msg.gen) || m.taskFlight != taskFlightReloading {
		return m, nil
	}
	m.endTaskFlight()
	m.reloadInFlightMeta = reloadMeta{}
	if msg.err != nil {
		m.clearReloadingStatus()
		if msg.meta.restoreFilters {
			// Roll the filters back so the UI never shows an unexplained
			// empty list after a rejected filter expression.
			m.filters = msg.meta.prevFilters
			m.showErrorTimed(fmt.Errorf("filter error: %w", msg.err))
			return m, nil
		}
		m.showError(fmt.Errorf("reloading tasks: %w", msg.err))
		return m, nil
	}

	data := msg.data
	m.processTasks(&data)
	m.renderTasks(data)
	m.initialLoadPending = false
	added := m.selectAddedTask()

	var model tea.Model = m
	var cmd tea.Cmd
	switch msg.meta.reason {
	case reloadReasonShell:
		model, cmd = m.finishShellReload(msg.meta)
	case reloadReasonEdit:
		model, cmd = m.finishEditReload(msg.meta)
	default:
		m.clearReloadingStatus()
	}
	return model, tea.Batch(cmd, added)
}

func (m *Model) finishShellReload(meta reloadMeta) (tea.Model, tea.Cmd) {
	if meta.selectedID != 0 {
		_ = m.selectTaskByID(meta.selectedID)
	}
	output := shellOutput(meta.shellResult, meta.shellErr)
	if strings.TrimSpace(output) == "" {
		if meta.shellErr != nil {
			m.showError(meta.shellErr)
		} else {
			m.statusMsg = fmt.Sprintf("task %s completed", strings.Join(meta.shellResult.Args, " "))
		}
		return m, nil
	}
	m.showShellOutput(shellTitle(meta.shellResult, meta.shellErr), output)
	return m, nil
}

func (m *Model) finishEditReload(meta reloadMeta) (tea.Model, tea.Cmd) {
	id := meta.editID
	m.editID = 0
	if id == 0 {
		return m, nil
	}
	return m, m.startBlink(id, false)
}

// applySearchLocally re-renders the rows for the current search regex (nil
// clears the highlights) and moves the cursor to the first match.
func (m *Model) applySearchLocally() {
	m.rerenderLocal()
	m.updateTableHeight()
	if len(m.searchMatches) == 0 {
		return
	}
	match := m.searchMatches[m.searchIndex]
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(match.row)
	m.tbl.SetColumnCursor(match.col)
	m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
}

func (m *Model) captureReloadSnapshot() reloadSnapshot {
	return reloadSnapshot{
		filters:         append([]string(nil), m.filters...),
		ultraFilterIDs:  append([]int(nil), m.ultraFilteredTaskIDs()...),
		completedWindow: m.completedWindow,
	}
}

func (m *Model) clearReloadingStatus() {
	if m.statusMsg == "Reloading…" || m.statusMsg == "Loading tasks…" {
		m.statusMsg = ""
	}
}
