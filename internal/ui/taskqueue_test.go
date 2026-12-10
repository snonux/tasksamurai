package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

// queueRecordingTaskwarrior records every write in call order so tests can
// assert what the queue ran, in which order and against which address. A
// writer is kept "in flight" by simply not running its Cmd yet, which is
// exactly how a slow task(1) looks to the model.
type queueRecordingTaskwarrior struct {
	fakeTaskwarrior
	calls       []string
	priorityErr error
}

func (f *queueRecordingTaskwarrior) SetPriorityContext(_ context.Context, addr, priority string) error {
	f.calls = append(f.calls, "priority "+addr+" "+priority)
	return f.priorityErr
}

func (f *queueRecordingTaskwarrior) StartContext(_ context.Context, addr string) error {
	f.calls = append(f.calls, "start "+addr)
	return nil
}

func (f *queueRecordingTaskwarrior) StopContext(_ context.Context, addr string) error {
	f.calls = append(f.calls, "stop "+addr)
	return nil
}

func (f *queueRecordingTaskwarrior) DoneContext(_ context.Context, addr string) error {
	f.calls = append(f.calls, "done "+addr)
	return nil
}

func (f *queueRecordingTaskwarrior) AnnotateContext(_ context.Context, addr, value string) error {
	f.calls = append(f.calls, "annotate "+addr+" "+value)
	return nil
}

var _ task.Taskwarrior = (*queueRecordingTaskwarrior)(nil)

func newQueueTestModel(t *testing.T) (Model, *queueRecordingTaskwarrior) {
	t.Helper()
	fake := &queueRecordingTaskwarrior{fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()}}
	m := newBlinkTestModel(t, fake)
	// Blink ticks are real timers; the queue behaviour does not need them.
	m.blinkEnabled = false
	return m, fake
}

// setPriority submits a priority change for the task with uuid, as the
// priority picker does on Enter.
func setPriority(m *Model, uuid, priority string) tea.Cmd {
	return m.scheduleMutateReload("Setting priority…",
		mutateMeta{addr: uuid, patch: func(t *task.Task) { t.Priority = priority }},
		func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.SetPriorityContext(ctx, uuid, priority)
		})
}

// While task(1) is busy with one write, further changes are accepted, shown
// on screen and written afterwards in order. Nothing is rejected as Busy.
func TestWritesQueueBehindRunningWriter(t *testing.T) {
	m, fake := newQueueTestModel(t)

	first := setPriority(&m, "one", "H")
	if first == nil || m.taskFlight != taskFlightMutating {
		t.Fatalf("first write did not start: flight = %v", m.taskFlight)
	}
	if cmd := setPriority(&m, "two", "L"); cmd != nil {
		t.Fatalf("second write started while the first was still running")
	}
	if cmd := m.toggleStartTask(*m.taskByUUID("two")); cmd != nil {
		t.Fatalf("third write started while the first was still running")
	}

	if strings.Contains(m.statusMsg, "Busy") {
		t.Fatalf("statusMsg = %q, want no Busy reject", m.statusMsg)
	}
	if got := m.unwrittenChanges(); got != 3 {
		t.Fatalf("unwritten changes = %d, want 3", got)
	}
	if !strings.Contains(m.visibleStatusMsg(), "[writing 3]") {
		t.Fatalf("status line = %q, want the pending count", m.visibleStatusMsg())
	}
	two := m.taskByUUID("two")
	if two.Priority != "L" || two.Start == "" || !m.isPendingWrite(*two) {
		t.Fatalf("queued changes not shown: priority=%q start=%q pending=%v", two.Priority, two.Start, m.isPendingWrite(*two))
	}
	if len(fake.calls) != 0 {
		t.Fatalf("task was called inside Update: %v", fake.calls)
	}

	exportsBefore := len(fake.exportFilters)
	drainCmds(t, &m, first)

	want := []string{"priority one H", "priority two L", "start two"}
	if strings.Join(fake.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
	// One export confirms all three writes.
	if got := len(fake.exportFilters) - exportsBefore; got != 1 {
		t.Fatalf("exports after 3 queued writes = %d, want 1", got)
	}
	if m.taskFlight != taskFlightIdle || m.unwrittenChanges() != 0 || len(m.pendingUUIDs) != 0 {
		t.Fatalf("queue not drained: flight=%v unwritten=%d pending=%v", m.taskFlight, m.unwrittenChanges(), m.pendingUUIDs)
	}
}

// Opening inputs and moving around never waits for a running write.
func TestKeysStayLiveWhileWriterRuns(t *testing.T) {
	m, _ := newQueueTestModel(t)
	if cmd := setPriority(&m, "one", "H"); cmd == nil {
		t.Fatalf("write did not start")
	}

	row := m.tbl.Cursor()
	pressKey(&m, 'j')
	if m.tbl.Cursor() == row {
		t.Fatalf("navigation blocked while a write was running")
	}
	pressKey(&m, 'a')
	if !m.annotating {
		t.Fatalf("annotation input did not open while a write was running: status %q", m.statusMsg)
	}
	m.annotateInput.SetValue("note")
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if m.annotating || len(m.jobs) != 1 {
		t.Fatalf("commit while busy: annotating=%v queued=%d, want closed input and one queued job", m.annotating, len(m.jobs))
	}
}

// A user's write never waits for an export: the running reload is cancelled
// and re-run once the write is done.
func TestWriterSupersedesRunningReload(t *testing.T) {
	m, fake := newQueueTestModel(t)

	reload := m.scheduleTaskReload(reloadMeta{})
	if reload == nil || m.taskFlight != taskFlightReloading {
		t.Fatalf("reload did not start")
	}
	staleGen := m.taskOpGen
	write := setPriority(&m, "one", "H")
	if write == nil || m.taskFlight != taskFlightMutating {
		t.Fatalf("write did not take the gate from the reload: flight = %v", m.taskFlight)
	}
	if !m.reloadWanted {
		t.Fatalf("superseded reload was not kept as owed")
	}

	// The cancelled export's late result must not be applied.
	mv, _ := (&m).Update(taskReloadDoneMsg{gen: staleGen, data: reloadData{}})
	m = *mv.(*Model)
	if len(m.tasks) != 2 || m.taskFlight != taskFlightMutating {
		t.Fatalf("stale reload result was applied")
	}

	exportsBefore := len(fake.exportFilters)
	drainCmds(t, &m, write)
	if got := len(fake.exportFilters) - exportsBefore; got != 1 || m.reloadWanted {
		t.Fatalf("owed reload: exports=%d wanted=%v, want exactly one export", got, m.reloadWanted)
	}
}

// A failed write puts the real state back and drops the later changes typed
// against the same task; changes to other tasks still run.
func TestFailedWriteRevertsRowAndDropsItsFollowers(t *testing.T) {
	m, fake := newQueueTestModel(t)
	fake.priorityErr = errors.New("locked")

	first := setPriority(&m, "one", "H")
	m.toggleStartTask(*m.taskByUUID("one"))
	m.toggleStartTask(*m.taskByUUID("two"))
	if len(m.jobs) != 2 {
		t.Fatalf("queued jobs = %d, want 2", len(m.jobs))
	}

	drainCmds(t, &m, first)

	want := []string{"priority one H", "start two"}
	if strings.Join(fake.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v (follower for task one dropped)", fake.calls, want)
	}
	one := m.taskByUUID("one")
	if one.Priority != "" || one.Start != "" || m.isPendingWrite(*one) {
		t.Fatalf("failed write not reverted: priority=%q start=%q pending=%v", one.Priority, one.Start, m.isPendingWrite(*one))
	}
	if len(m.pendingUUIDs) != 0 {
		t.Fatalf("pending markers left behind: %v", m.pendingUUIDs)
	}
}

// Queued jobs must address tasks by UUID: an earlier done renumbers the
// pending IDs, so the ID seen at press time would hit a different task.
func TestQueuedWritesAddressByUUID(t *testing.T) {
	m, fake := newQueueTestModel(t)

	first := m.markTaskDone(*m.taskByUUID("one"))
	m.toggleStartTask(*m.taskByUUID("two"))
	drainCmds(t, &m, first)

	want := []string{"done one", "start two"}
	if strings.Join(fake.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

// The first q with unwritten changes finishes them before quitting; a second
// q quits at once.
func TestQuitWaitsForUnwrittenChanges(t *testing.T) {
	m, fake := newQueueTestModel(t)
	first := setPriority(&m, "one", "H")
	setPriority(&m, "two", "L")

	if cmd := pressKey(&m, 'q'); cmd != nil {
		t.Fatalf("first q quit with unwritten changes")
	}
	if !m.quitWhenDrained || !strings.Contains(m.statusMsg, "Writing 2 changes") {
		t.Fatalf("quitWhenDrained=%v status=%q, want deferred quit", m.quitWhenDrained, m.statusMsg)
	}

	mv, next := (&m).Update(cmdMsg[mutateDoneMsg](t, first))
	m = *mv.(*Model)
	mv, quit := (&m).Update(cmdMsg[mutateDoneMsg](t, next))
	m = *mv.(*Model)
	if len(fake.calls) != 2 {
		t.Fatalf("calls before quit = %v, want both writes", fake.calls)
	}
	if quit == nil {
		t.Fatalf("no quit after the last write")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatalf("command after the last write = %T, want quit", quit())
	}
}

func TestSecondQuitKeyQuitsAtOnce(t *testing.T) {
	m, _ := newQueueTestModel(t)
	setPriority(&m, "one", "H")
	pressKey(&m, 'q')
	quit := pressKey(&m, 'q')
	if quit == nil {
		t.Fatalf("second q did not quit")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatalf("second q returned %T, want quit", quit())
	}
}

func TestOtherKeyCancelsDeferredQuit(t *testing.T) {
	m, _ := newQueueTestModel(t)
	setPriority(&m, "one", "H")
	pressKey(&m, 'q')
	pressKey(&m, 'j')
	if m.quitWhenDrained {
		t.Fatalf("deferred quit survived another key press")
	}
}

// Search highlights come from the rows in memory; no export is needed.
func TestSearchDoesNotExport(t *testing.T) {
	m, fake := newQueueTestModel(t)
	exportsBefore := len(fake.exportFilters)

	pressKey(&m, '/')
	m.searchInput.SetValue("beta")
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if cmd != nil || m.taskFlight != taskFlightIdle {
		t.Fatalf("search scheduled Taskwarrior work")
	}
	if len(m.searchMatches) == 0 || m.tbl.Cursor() != 1 {
		t.Fatalf("matches=%d cursor=%d, want a match on row 1", len(m.searchMatches), m.tbl.Cursor())
	}
	if len(fake.exportFilters) != exportsBefore {
		t.Fatalf("search ran an export")
	}
}

// With a deferred load the constructor returns an empty model without
// calling task(1); Init starts the first export in the background.
func TestDeferredLoadDrawsBeforeFirstExport(t *testing.T) {
	fake := &fakeTaskwarrior{tasks: blinkTasks()}
	m, err := NewWithTaskwarrior(nil, "firefox", fake, WithDeferredLoad())
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	if len(fake.exportFilters) != 0 || len(m.tasks) != 0 {
		t.Fatalf("constructor exported: exports=%d tasks=%d", len(fake.exportFilters), len(m.tasks))
	}
	// The empty model must render before any data has arrived.
	_ = (&m).View()

	cmd := (&m).Init()
	if cmd == nil || m.taskFlight != taskFlightReloading || m.statusMsg != "Loading tasks…" {
		t.Fatalf("Init: flight=%v status=%q, want the first export running", m.taskFlight, m.statusMsg)
	}
	drainCmds(t, &m, cmd)
	if len(m.tasks) != 2 || m.initialLoadPending || m.statusMsg != "" {
		t.Fatalf("after first export: tasks=%d pending=%v status=%q", len(m.tasks), m.initialLoadPending, m.statusMsg)
	}
}

// Ultra card heights are cached: moving the cursor must not render every
// card again.
func TestUltraCardHeightsAreCached(t *testing.T) {
	m, _ := newQueueTestModel(t)
	m.showUltra = true
	m.ultraEnsureVisible()
	cached := len(m.ultraHeights)
	if cached == 0 {
		t.Fatalf("no card heights cached")
	}
	m.ultraEnsureVisible()
	if len(m.ultraHeights) != cached {
		t.Fatalf("cache grew from %d to %d on an unchanged list", cached, len(m.ultraHeights))
	}
}
