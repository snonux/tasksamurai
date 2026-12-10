package ui

import (
	"context"
	"fmt"
)

// supersedeReload cancels the running export so a writer (or a newer reload)
// can take the gate at once, and records that the export is still owed with
// the same follow-up work. The cancelled Cmd's late result fails the
// generation check and is dropped.
func (m *Model) supersedeReload() {
	if m.taskFlight != taskFlightReloading {
		return
	}
	meta := m.reloadInFlightMeta
	m.recreateTaskContext()
	m.taskOpGen++
	m.endTaskFlight()
	m.wantReload(meta)
}

// taskFlightKind is the single-flight gate for external Taskwarrior work.
// At most one non-idle kind runs at a time so concurrent task(1) writers
// (and writer vs export races) cannot overlap. See docs/async-task-commands.md.
//
// The gate never rejects the user. Writers (shell, mutating, editing) that
// arrive while another writer runs wait in the job queue (queuedactions.go);
// reads (reloading, completing) yield to writers and are re-run afterwards.
type taskFlightKind int

const (
	taskFlightIdle taskFlightKind = iota
	taskFlightCompleting
	taskFlightShell
	taskFlightMutating
	taskFlightReloading
	// taskFlightEditing covers `task edit` in the foreground editor. It is a
	// writer like any other, so it must not overlap a queued mutation.
	taskFlightEditing
)

func (k taskFlightKind) String() string {
	switch k {
	case taskFlightIdle:
		return "idle"
	case taskFlightCompleting:
		return "completing"
	case taskFlightShell:
		return "shell"
	case taskFlightMutating:
		return "mutating"
	case taskFlightReloading:
		return "reloading"
	case taskFlightEditing:
		return "editing"
	default:
		return fmt.Sprintf("taskFlightKind(%d)", int(k))
	}
}

// taskFlightState tracks in-flight Taskwarrior pipelines and a generation
// token so late tea.Msg results from superseded or quit-cancelled Cmds are
// ignored in Update.
type taskFlightState struct {
	taskFlight      taskFlightKind
	taskFlightLabel string
	taskOpGen       int
	// jobs holds writers submitted while another writer was running; they
	// start in order as each one finishes (see queuedactions.go).
	jobs []taskJob
	// currentJobUUID is the task the running writer targets ("" when it has
	// no single target), used to clear its pending marker and to drop its
	// queued followers when it fails.
	currentJobUUID string
	// pendingUUIDs counts submitted-but-unfinished writers per task. Rows of
	// such tasks show the optimistic value with a "not yet written" marker.
	pendingUUIDs map[string]int
	// reloadWanted/reloadWantedMeta record that an export is owed: after
	// writers finish, or because a running reload was cancelled to let a
	// writer through. It runs once the gate is free, so N queued writes cost
	// one export instead of N.
	reloadWanted     bool
	reloadWantedMeta reloadMeta
	// reloadInFlightMeta is the meta of the running reload, kept so the
	// reload can be re-requested unchanged when a writer supersedes it.
	reloadInFlightMeta reloadMeta
	// quitWhenDrained is set by the first q pressed while writes are still
	// pending: the program quits as soon as they are written.
	quitWhenDrained bool
	// addedSelect remembers which tasks existed before an add-task commit,
	// so the confirming reload can select and blink the new row.
	addedSelect map[string]struct{}
	// initialLoadPending is true until the first export has been applied.
	// The model starts empty so the TUI can draw before task(1) answers.
	initialLoadPending bool
}

// taskFlightBlocks reports whether a non-completion Taskwarrior pipeline is
// running. Completion loads are supersedable (any writer or reload may
// replace them), so they do not count.
func (m *Model) taskFlightBlocks() bool {
	return m.writerBusy() || m.taskFlight == taskFlightReloading
}

// writerBusy reports whether a task(1) writer holds the gate. New writers
// queue behind it; reloads wait for it.
func (m *Model) writerBusy() bool {
	switch m.taskFlight {
	case taskFlightShell, taskFlightMutating, taskFlightEditing:
		return true
	default:
		return false
	}
}

// unwrittenChanges counts writers that have been accepted but have not
// finished: the running one plus everything queued behind it.
func (m *Model) unwrittenChanges() int {
	n := len(m.jobs)
	if m.writerBusy() {
		n++
	}
	return n
}

// taskFlightActive is true for any non-idle flight, including completion
// loads. Used for auto-refresh skipping.
func (m *Model) taskFlightActive() bool {
	return m.taskFlight != taskFlightIdle
}

// recreateTaskContext cancels the parent Taskwarrior context and installs a
// fresh one so superseded Cmds stop and later ops are not stuck on a
// cancelled parent. Do not call this from quit — quit should leave the
// context cancelled.
func (m *Model) recreateTaskContext() {
	if m.cancelTaskContext != nil {
		m.cancelTaskContext()
	}
	m.taskContext, m.cancelTaskContext = context.WithCancel(context.Background())
}

// beginTaskFlight arms the single-flight gate. Returns false when another
// blocking flight is already active; callers queue (writers) or defer
// (reloads) before calling, so false is a programming error, not a user-
// visible Busy. A completion load may be superseded by shell/mutate/reload;
// supersede cancels the previous Cmd via context recreate. Always bumps
// taskOpGen on success so stale msgs from the previous flight are ignored.
func (m *Model) beginTaskFlight(kind taskFlightKind, label string) bool {
	if kind == taskFlightIdle {
		return false
	}
	if m.taskFlightBlocks() {
		return false
	}
	if m.taskFlight == taskFlightCompleting && kind == taskFlightCompleting {
		return false
	}
	if m.taskFlight == taskFlightCompleting && kind != taskFlightCompleting {
		// Stop the completion Cmd (shared parent ctx) before starting a writer.
		m.shellCompletionLoad = false
		m.recreateTaskContext()
	}
	m.taskFlight = kind
	m.taskFlightLabel = label
	m.taskOpGen++
	if label != "" {
		m.statusMsg = label
	}
	return true
}

// endTaskFlight clears the gate after a matching DoneMsg is applied.
func (m *Model) endTaskFlight() {
	m.taskFlight = taskFlightIdle
	m.taskFlightLabel = ""
}

// invalidateTaskFlights bumps the generation and clears flight state so late
// Cmd results are ignored. Used on quit after cancelling the parent context.
// Queued jobs and the owed reload are dropped too, so nothing can start a
// task command after quit.
func (m *Model) invalidateTaskFlights() {
	m.taskOpGen++
	m.jobs = nil
	m.currentJobUUID = ""
	m.pendingUUIDs = nil
	m.reloadWanted = false
	m.reloadWantedMeta = reloadMeta{}
	m.shellCompletionLoad = false
	m.endTaskFlight()
}

// cancelCompletingFlight stops an in-flight completion load (e.g. Esc from
// the shell prompt) without starting a replacement pipeline.
func (m *Model) cancelCompletingFlight() {
	if m.taskFlight != taskFlightCompleting {
		return
	}
	m.shellCompletionLoad = false
	m.recreateTaskContext()
	m.taskOpGen++
	m.endTaskFlight()
}

// matchesTaskOpGen reports whether msgGen is the current live flight
// generation. Gen 0 is never live (no beginTaskFlight yet).
func (m *Model) matchesTaskOpGen(msgGen int) bool {
	return msgGen != 0 && msgGen == m.taskOpGen
}
