package ui

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

func TestBeginTaskFlightSupersedesCompleting(t *testing.T) {
	m := Model{}
	m.initTaskContext()
	oldCtx := m.taskContext
	if !m.beginTaskFlight(taskFlightCompleting, "") {
		t.Fatal("expected completing flight to start")
	}
	m.shellCompletionLoad = true
	completingGen := m.taskOpGen

	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("shell should supersede completing")
	}
	if m.taskFlight != taskFlightShell {
		t.Fatalf("taskFlight = %s, want shell", m.taskFlight)
	}
	if m.shellCompletionLoad {
		t.Fatal("superseding completing should clear shellCompletionLoad")
	}
	if m.taskOpGen == completingGen {
		t.Fatal("expected taskOpGen to bump when superseding")
	}
	if oldCtx.Err() == nil {
		t.Fatal("supersede should cancel the previous task context")
	}
	if m.taskContext == oldCtx || m.taskContext.Err() != nil {
		t.Fatal("supersede should install a fresh live task context")
	}
	if m.matchesTaskOpGen(completingGen) {
		t.Fatal("stale completing gen should not match")
	}
}

func TestBeginTaskFlightRejectsSecondBlockingFlight(t *testing.T) {
	m := Model{}
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("expected shell flight to start")
	}
	if m.beginTaskFlight(taskFlightReloading, "Reloading…") {
		t.Fatal("second blocking flight should be rejected")
	}
	if !m.writerBusy() || m.unwrittenChanges() != 1 {
		t.Fatal("shell flight should count as a running writer")
	}
}

func TestShellCompletionLoadCmdDoesNotCloseOverModel(t *testing.T) {
	tw := &completionSourcesTaskwarrior{}
	cmd := shellCompletionLoadCmd(context.Background(), tw, 7)
	msg := cmd()
	got, ok := msg.(shellCompletionMsg)
	if !ok {
		t.Fatalf("got %T, want shellCompletionMsg", msg)
	}
	if got.gen != 7 {
		t.Fatalf("gen = %d, want 7", got.gen)
	}
	if !tw.called {
		t.Fatal("expected LoadCompletionSources to be called on the snapshotted client")
	}
}

type completionSourcesTaskwarrior struct {
	fakeTaskwarrior
	called bool
}

func (f *completionSourcesTaskwarrior) LoadCompletionSources(context.Context) task.CompletionSources {
	f.called = true
	return task.CompletionSources{Commands: []string{"next"}}
}

// Enter on the `:` prompt while another writer runs closes the prompt at
// once and queues the command behind that writer.
func TestShellEnterQueuedWhileWriterBusy(t *testing.T) {
	fake := &completionSourcesTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{
			tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("expected completion load cmd when idle")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	for _, r := range "ls" {
		mv, _ = (&m).Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	if !m.beginTaskFlight(taskFlightMutating, "Deleting…") {
		t.Fatal("could not arm a writer flight")
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if cmd != nil {
		t.Fatal("Enter should not start the shell command while another writer runs")
	}
	if m.shellActive {
		t.Fatal("Enter should close the shell prompt even while busy")
	}
	if len(m.jobs) != 1 || m.jobs[0].kind != taskFlightShell {
		t.Fatalf("queued jobs = %d, want the shell command", len(m.jobs))
	}
	if strings.Contains(m.statusMsg, "Busy") {
		t.Fatalf("statusMsg = %q, want no Busy reject", m.statusMsg)
	}
}

func TestStaleShellDoneMsgIgnored(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell flight")
	}
	liveGen := m.taskOpGen
	m.invalidateTaskFlights()
	// Re-arm a newer shell flight so flight kind is shell but gen differs.
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("re-arm shell")
	}

	mv, cmd := (&m).Update(shellDoneMsg{
		result: task.RunResult{Args: []string{"ls"}},
		gen:    liveGen,
	})
	m = *mv.(*Model)
	if cmd != nil {
		t.Fatalf("stale done unexpectedly returned cmd")
	}
	if m.taskFlight != taskFlightShell {
		t.Fatalf("stale done cleared flight: %s", m.taskFlight)
	}
}

func TestShellDoneRequiresMatchingFlightKind(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	if !m.beginTaskFlight(taskFlightCompleting, "") {
		t.Fatal("arm completing")
	}
	gen := m.taskOpGen
	baselineTasks := len(m.tasks)

	mv, _ := (&m).Update(shellDoneMsg{
		result: task.RunResult{Args: []string{"ls"}},
		gen:    gen,
	})
	m = *mv.(*Model)
	if m.taskFlight != taskFlightCompleting {
		t.Fatalf("wrong-kind done cleared flight: %s", m.taskFlight)
	}
	if len(m.tasks) != baselineTasks {
		t.Fatal("wrong-kind shell done should not reload")
	}
}

func TestZeroGenShellDoneIgnored(t *testing.T) {
	m := Model{}
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	mv, _ := (&m).Update(shellDoneMsg{gen: 0})
	m = *mv.(*Model)
	if m.taskFlight != taskFlightShell {
		t.Fatal("gen 0 done should be ignored")
	}
}

func TestQuitInvalidatesTaskFlights(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	liveGen := m.taskOpGen

	// The first q waits for the running writer; the second quits now.
	if _, wait := m.handleQuitKey(); wait != nil {
		t.Fatal("first q should wait for the running writer")
	}
	_, quitCmd := m.handleQuitKey()
	if quitCmd == nil {
		t.Fatal("want tea.Quit")
	}
	if m.taskFlightActive() {
		t.Fatalf("quit left flight active: %s", m.taskFlight)
	}
	if m.matchesTaskOpGen(liveGen) {
		t.Fatal("quit should invalidate the live gen")
	}

	mv, _ := (&m).Update(shellDoneMsg{
		result: task.RunResult{Args: []string{"ls"}},
		gen:    liveGen,
	})
	m = *mv.(*Model)
	if m.shellOutputVisible {
		t.Fatal("late shell done after quit should not apply UI")
	}
}

func TestStaleCompletionAfterSupersedeIgnored(t *testing.T) {
	fake := &completionSourcesTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{
			tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	if !m.beginTaskFlight(taskFlightCompleting, "") {
		t.Fatal("arm completing")
	}
	oldGen := m.taskOpGen
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("supersede with shell")
	}

	mv, _ := (&m).Update(shellCompletionMsg{
		sources: task.CompletionSources{Commands: []string{"bogus"}},
		gen:     oldGen,
	})
	m = *mv.(*Model)
	if m.taskFlight != taskFlightShell {
		t.Fatalf("stale completion cleared shell flight: %s", m.taskFlight)
	}
	if len(m.shellCompletion.Commands) != 0 {
		t.Fatalf("stale completion applied sources: %#v", m.shellCompletion.Commands)
	}
}

func TestAutoRefreshSkipsDuringFlight(t *testing.T) {
	fake := &countingExportTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{
			tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	baseline := fake.exports
	m.autoRefresh = true
	m.autoRefreshGen = 1
	m.autoRefreshInterval = time.Nanosecond

	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	mv, _ := (&m).Update(autoRefreshMsg{gen: 1})
	m = *mv.(*Model)
	if fake.exports != baseline {
		t.Fatalf("auto-refresh ran during flight: exports %d -> %d", baseline, fake.exports)
	}

	m.endTaskFlight()
	mv, cmd := (&m).Update(autoRefreshMsg{gen: 1})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("auto-refresh should schedule work when idle")
	}
	if m.taskFlight != taskFlightReloading {
		t.Fatalf("flight = %s, want reloading after auto-refresh tick", m.taskFlight)
	}
	if fake.exports != baseline {
		t.Fatal("auto-refresh exported synchronously in Update")
	}
	drainCmds(t, &m, cmd)
	if fake.exports != baseline+1 {
		t.Fatalf("auto-refresh exports = %d, want %d", fake.exports, baseline+1)
	}
}

type countingExportTaskwarrior struct {
	fakeTaskwarrior
	exports int
}

func (f *countingExportTaskwarrior) Export(ctx context.Context, filters ...string) ([]task.Task, error) {
	f.exports++
	return f.fakeTaskwarrior.Export(ctx, filters...)
}

func TestCancelCompletingFlightOnEsc(t *testing.T) {
	m := Model{}
	m.initTaskContext()
	oldCtx := m.taskContext
	if !m.beginTaskFlight(taskFlightCompleting, "") {
		t.Fatal("arm completing")
	}
	m.shellCompletionLoad = true
	m.cancelCompletingFlight()
	if m.taskFlightActive() {
		t.Fatalf("completing flight still active: %s", m.taskFlight)
	}
	if oldCtx.Err() == nil {
		t.Fatal("cancelCompletingFlight should cancel prior context")
	}
	if m.shellCompletionLoad {
		t.Fatal("shellCompletionLoad should be cleared")
	}
}

// No key is held back while a writer runs: prompts open, single-task actions
// are queued, navigation works.
func TestKeysAreNeverRejectedWhileWriterRuns(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "u1", Description: "a", Status: "pending"},
			{ID: 2, UUID: "u2", Description: "b", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = *mv.(*Model)
	// No blink: its tick would be the only command the s press returns.
	m.blinkEnabled = false
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = *mv.(*Model)
	if !m.prioritySelecting {
		t.Fatalf("p did not open the priority picker while busy: status %q", m.statusMsg)
	}
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = *mv.(*Model)

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = *mv.(*Model)
	if cmd != nil {
		t.Fatal("s should not start task(1) while another writer runs")
	}
	if len(m.jobs) != 1 || m.jobs[0].uuid != "u1" {
		t.Fatalf("queued jobs = %d, want the start of u1", len(m.jobs))
	}
	if m.taskByUUID("u1").Start == "" {
		t.Fatal("queued start is not shown on the row")
	}
	if strings.Contains(m.statusMsg, "Busy") {
		t.Fatalf("statusMsg = %q, want no Busy reject", m.statusMsg)
	}

	before := m.tbl.Cursor()
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = *mv.(*Model)
	if m.tbl.Cursor() == before && len(m.tasks) > 1 {
		t.Fatal("j should still navigate while busy")
	}
}

func TestBlankShellEnterCancelsCompleting(t *testing.T) {
	fake := &completionSourcesTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{
			tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("expected completion cmd")
	}
	// Leave completing in flight (do not deliver completion msg).
	if m.taskFlight != taskFlightCompleting {
		t.Fatalf("flight = %s, want completing", m.taskFlight)
	}
	oldCtx := m.taskContext

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if m.shellActive {
		t.Fatal("blank enter should close prompt")
	}
	if m.taskFlightActive() {
		t.Fatalf("blank enter should cancel completing, flight=%s", m.taskFlight)
	}
	if oldCtx.Err() == nil {
		t.Fatal("blank enter should cancel prior completion context")
	}
}

func TestUltraStartupQuitInvalidatesFlights(t *testing.T) {
	m := Model{ultraModeState: ultraModeState{ultraStartup: true}, ultraState: ultraState{showUltra: true}}
	m.initTaskContext()
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	liveGen := m.taskOpGen
	_, cmd := m.handleUltraExitKey(true)
	if cmd == nil {
		t.Fatal("want tea.Quit")
	}
	if m.matchesTaskOpGen(liveGen) {
		t.Fatal("ultra startup quit should invalidate gen")
	}
	if m.taskFlightActive() {
		t.Fatal("ultra startup quit should clear flight")
	}
}

func TestTaskFlightStateEndsCleanly(t *testing.T) {
	m := Model{}
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	m.endTaskFlight()
	if m.taskFlightActive() {
		t.Fatalf("flight still active: %s", m.taskFlight)
	}
	if m.writerBusy() || m.unwrittenChanges() != 0 {
		t.Fatal("writer still counted as busy after end")
	}
}

func TestQuitWithSearchDuringFlightClearsSearchNotApp(t *testing.T) {
	fake := &countingExportTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{
			tasks: []task.Task{{ID: 1, UUID: "u1", Description: "a", Status: "pending"}},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	baseline := fake.exports
	m.searchRegex = regexp.MustCompile("a")
	if !m.beginTaskFlight(taskFlightShell, "Running task…") {
		t.Fatal("arm shell")
	}
	_, cmd := m.handleQuitKey()
	if cmd != nil {
		t.Fatal("q must not start reload while a non-reload flight is live")
	}
	if m.searchRegex != nil {
		t.Fatal("q should clear search")
	}
	if m.taskFlight != taskFlightShell {
		t.Fatalf("flight = %s, want shell left intact", m.taskFlight)
	}
	if fake.exports != baseline {
		t.Fatalf("unexpected export during search-clear: %d -> %d", baseline, fake.exports)
	}
}
