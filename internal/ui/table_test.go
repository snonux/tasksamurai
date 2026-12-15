package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.buetow.org/tasksamurai/internal/task"
)

type fakeTaskwarrior struct {
	tasks                  []task.Task
	exportFilters          [][]string
	addLines               []string
	recurrences            []fakeRecurrenceChange
	seriesRecurrences      []fakeSeriesRecurrenceChange
	setRecurrenceErr       error
	setSeriesRecurrenceErr error
}

var _ task.Taskwarrior = (*fakeTaskwarrior)(nil)

type fakeRecurrenceChange struct {
	id  string
	rec string
}

type fakeSeriesRecurrenceChange struct {
	rootUUID string
	rec      string
}

func (f *fakeTaskwarrior) Export(_ context.Context, filters ...string) ([]task.Task, error) {
	f.exportFilters = append(f.exportFilters, append([]string(nil), filters...))
	return append([]task.Task(nil), f.tasks...), nil
}

func (f *fakeTaskwarrior) AddLineContext(_ context.Context, line string) error {
	f.addLines = append(f.addLines, line)
	f.tasks = append(f.tasks, task.Task{
		ID:          len(f.tasks) + 1,
		UUID:        fmt.Sprintf("fake-%d", len(f.tasks)+1),
		Description: line,
		Status:      "pending",
	})
	return nil
}

func (f *fakeTaskwarrior) SortTasks(tasks []task.Task) {
	task.SortTasks(tasks)
}

func (f *fakeTaskwarrior) TotalTasks(tasks []task.Task) int {
	return task.TotalTasks(tasks)
}

func (f *fakeTaskwarrior) InProgressTasks(tasks []task.Task) int {
	return task.InProgressTasks(tasks)
}

func (f *fakeTaskwarrior) CompletedTasks(tasks []task.Task) int {
	return task.CompletedTasks(tasks)
}

func (f *fakeTaskwarrior) DueTasks(tasks []task.Task, now time.Time) int {
	return task.DueTasks(tasks, now)
}

func (f *fakeTaskwarrior) EditCmd(string) *exec.Cmd {
	f.unexpected("EditCmd")
	return nil
}

func (f *fakeTaskwarrior) RunShellLine(context.Context, string) (task.RunResult, error) {
	f.unexpected("RunShellLine")
	return task.RunResult{}, nil
}

func (f *fakeTaskwarrior) LoadCompletionSources(context.Context) task.CompletionSources {
	f.unexpected("LoadCompletionSources")
	return task.CompletionSources{}
}

func (f *fakeTaskwarrior) AnnotateContext(context.Context, string, string) error {
	f.unexpected("AnnotateContext")
	return nil
}

func (f *fakeTaskwarrior) ReplaceAnnotations(context.Context, string, string) error {
	f.unexpected("ReplaceAnnotations")
	return nil
}

func (f *fakeTaskwarrior) SetDescriptionContext(context.Context, string, string) error {
	f.unexpected("SetDescriptionContext")
	return nil
}

func (f *fakeTaskwarrior) AddTagsContext(context.Context, string, []string) error {
	f.unexpected("AddTagsContext")
	return nil
}

func (f *fakeTaskwarrior) RemoveTagsContext(context.Context, string, []string) error {
	f.unexpected("RemoveTagsContext")
	return nil
}

func (f *fakeTaskwarrior) SetDueDateContext(context.Context, string, string) error {
	f.unexpected("SetDueDateContext")
	return nil
}

func (f *fakeTaskwarrior) SetRecurrenceContext(_ context.Context, addr string, rec string) error {
	f.recurrences = append(f.recurrences, fakeRecurrenceChange{id: addr, rec: rec})
	return f.setRecurrenceErr
}

func (f *fakeTaskwarrior) SetRecurringSeriesRecurrenceContext(_ context.Context, rootUUID, rec string) error {
	f.seriesRecurrences = append(f.seriesRecurrences, fakeSeriesRecurrenceChange{rootUUID: rootUUID, rec: rec})
	return f.setSeriesRecurrenceErr
}

func (f *fakeTaskwarrior) SetProjectContext(context.Context, string, string) error {
	f.unexpected("SetProjectContext")
	return nil
}

func (f *fakeTaskwarrior) SetPriorityContext(context.Context, string, string) error {
	f.unexpected("SetPriorityContext")
	return nil
}

func (f *fakeTaskwarrior) StartContext(context.Context, string) error {
	f.unexpected("StartContext")
	return nil
}

func (f *fakeTaskwarrior) StopContext(context.Context, string) error {
	f.unexpected("StopContext")
	return nil
}

func (f *fakeTaskwarrior) DoneContext(context.Context, string) error {
	f.unexpected("DoneContext")
	return nil
}

func (f *fakeTaskwarrior) SetStatusUUIDContext(context.Context, string, string) error {
	f.unexpected("SetStatusUUIDContext")
	return nil
}

func (f *fakeTaskwarrior) RecurringSeries(context.Context, string) ([]task.Task, error) {
	f.unexpected("RecurringSeries")
	return nil, nil
}

func (f *fakeTaskwarrior) unexpected(method string) {
	panic(fmt.Sprintf("unexpected fake Taskwarrior call: %s", method))
}

func ctrlRKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
}

// drainCmds runs cmd (and any follow-up cmds returned by Update) so tests can
// resolve async Taskwarrior reload/shell flights that Phase A schedules.
// Auto-refresh Tick cmds are not followed, to avoid an infinite reschedule loop.
func drainCmds(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := make([]tea.Cmd, 0, 8)
	if cmd != nil {
		queue = append(queue, cmd)
	}
	for i := 0; i < 32 && len(queue) > 0; i++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		if _, ok := msg.(autoRefreshMsg); ok {
			// Do not feed ticks back into Update; that would reschedule forever.
			continue
		}
		mv, next := m.Update(msg)
		*m = *mv.(*Model)
		if next != nil {
			queue = append(queue, next)
		}
	}
	if len(queue) > 0 {
		t.Fatalf("drainCmds: command chain did not finish")
	}
}

// cmdMsg runs cmd, expanding batches, and returns the first message of type
// T. Tests use it to pick one pipeline result out of a batch that also holds
// blink ticks, and to keep a writer "in flight" simply by not running it yet.
func cmdMsg[T tea.Msg](t *testing.T, cmd tea.Cmd) T {
	t.Helper()
	return pickMsg[T](t, runCmdMsgs(cmd))
}

// pickMsg returns the first message of type T from msgs. Use it with
// runCmdMsgs when several results of one batch are needed: a batch holding a
// tea.Tick must only be run once, because the tick's timer fires only once.
func pickMsg[T tea.Msg](t *testing.T, msgs []tea.Msg) T {
	t.Helper()
	for _, msg := range msgs {
		if typed, ok := msg.(T); ok {
			return typed
		}
	}
	var zero T
	t.Fatalf("command produced no %T", zero)
	return zero
}

func TestNewWithTaskwarriorUsesFakeForAddTask(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "existing", Status: "pending"},
		},
	}

	m, err := NewWithTaskwarrior([]string{"project:home"}, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	if len(fake.exportFilters) != 1 {
		t.Fatalf("export calls = %d, want 1", len(fake.exportFilters))
	}
	if !reflect.DeepEqual(fake.exportFilters[0], []string{"project:home", "status:pending"}) {
		t.Fatalf("export filters = %v", fake.exportFilters[0])
	}

	m.addingTask = true
	m.addInput.SetValue("new task +agent")
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	if !reflect.DeepEqual(fake.addLines, []string{"new task +agent"}) {
		t.Fatalf("add lines = %v", fake.addLines)
	}
	if len(fake.exportFilters) != 2 {
		t.Fatalf("export calls after add = %d, want 2", len(fake.exportFilters))
	}
	if len(m.tasks) != 2 {
		t.Fatalf("model tasks = %d, want 2", len(m.tasks))
	}
	if m.tasks[1].Description != "new task +agent" {
		t.Fatalf("added task description = %q", m.tasks[1].Description)
	}
}

func TestNewWithTaskwarriorRejectsNilClient(t *testing.T) {
	tests := []struct {
		name string
		tw   task.Taskwarrior
	}{
		{name: "plain nil", tw: nil},
		{name: "typed nil", tw: (*fakeTaskwarrior)(nil)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewWithTaskwarrior(nil, "firefox", tc.tw)
			if err == nil {
				t.Fatalf("NewWithTaskwarrior with nil client succeeded")
			}
			if got, want := err.Error(), "taskwarrior client is nil"; got != want {
				t.Fatalf("NewWithTaskwarrior error = %q, want %q", got, want)
			}
		})
	}
}

func TestHandleShowTaskDetailTracksTaskUUID(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "original detail", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).handleShowTaskDetail()
	m = *mv.(*Model)

	if !m.showTaskDetail {
		t.Fatalf("detail view was not shown")
	}
	if m.currentTaskDetailUUID != "fake-1" {
		t.Fatalf("current detail task UUID = %q, want fake-1", m.currentTaskDetailUUID)
	}
	if m.currentTaskDetailFallbackID != 0 {
		t.Fatalf("current detail fallback ID = %d, want 0", m.currentTaskDetailFallbackID)
	}
	if got := m.renderTaskDetail(); !strings.Contains(got, "original detail") {
		t.Fatalf("rendered detail %q does not include original task description", got)
	}
}

func TestHandleShowTaskDetailFallsBackToTaskIDWhenUUIDMissing(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, Description: "legacy detail", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).handleShowTaskDetail()
	m = *mv.(*Model)

	if m.currentTaskDetailUUID != "" {
		t.Fatalf("current detail task UUID = %q, want empty fallback", m.currentTaskDetailUUID)
	}
	if m.currentTaskDetailFallbackID != 1 {
		t.Fatalf("current detail fallback ID = %d, want 1", m.currentTaskDetailFallbackID)
	}
	if got := m.renderTaskDetail(); !strings.Contains(got, "legacy detail") {
		t.Fatalf("rendered detail %q does not include legacy task description", got)
	}
}

func TestTaskDetailUsesReplacedTaskSlice(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "old detail", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).handleShowTaskDetail()
	m = *mv.(*Model)
	m.tasks = []task.Task{
		{ID: 1, UUID: "fake-1", Description: "new detail", Status: "pending"},
	}

	got := m.renderTaskDetail()
	if !strings.Contains(got, "new detail") {
		t.Fatalf("rendered detail %q does not include replacement task description", got)
	}
	if strings.Contains(got, "old detail") {
		t.Fatalf("rendered detail %q still includes stale task description", got)
	}
}

func TestTaskDetailRejectsSameNumericIDDifferentUUIDAfterReload(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "original detail", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).handleShowTaskDetail()
	m = *mv.(*Model)
	m.tasks = []task.Task{
		{ID: 1, UUID: "fake-2", Description: "wrong detail", Status: "pending"},
	}

	m.refreshCurrentTaskDetail()

	if m.showTaskDetail {
		t.Fatalf("detail view stayed open for different UUID with same numeric ID")
	}
	if m.currentTaskDetailUUID != "" {
		t.Fatalf("current detail task UUID = %q, want cleared", m.currentTaskDetailUUID)
	}
	if m.currentTaskDetailFallbackID != 0 {
		t.Fatalf("current detail fallback ID = %d, want 0", m.currentTaskDetailFallbackID)
	}
	if got := m.renderTaskDetail(); got != "No task selected" {
		t.Fatalf("rendered detail = %q, want no task selected", got)
	}
}

func TestTaskDetailUsesSameUUIDAfterNumericIDChanges(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "old detail", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).handleShowTaskDetail()
	m = *mv.(*Model)
	m.tasks = []task.Task{
		{ID: 7, UUID: "fake-1", Description: "renumbered detail", Status: "pending"},
	}

	m.refreshCurrentTaskDetail()

	if !m.showTaskDetail {
		t.Fatalf("detail view closed for same UUID with new numeric ID")
	}
	current := m.currentDetailTask()
	if current == nil {
		t.Fatalf("current detail task was nil")
	}
	if current.ID != 7 {
		t.Fatalf("current detail task ID = %d, want 7", current.ID)
	}
	got := m.renderTaskDetail()
	if !strings.Contains(got, "renumbered detail") {
		t.Fatalf("rendered detail %q does not include renumbered task description", got)
	}
	if strings.Contains(got, "old detail") {
		t.Fatalf("rendered detail %q still includes stale task description", got)
	}
}

func TestRefreshCurrentTaskDetailClosesMissingTask(t *testing.T) {
	m := Model{
		detailViewState: detailViewState{
			showTaskDetail:        true,
			currentTaskDetailUUID: "fake-1",
		},
		tasks: []task.Task{
			{ID: 2, UUID: "fake-2", Description: "different task", Status: "pending"},
		},
	}

	m.refreshCurrentTaskDetail()

	if m.showTaskDetail {
		t.Fatalf("detail view stayed open for missing task")
	}
	if m.currentTaskDetailUUID != "" {
		t.Fatalf("current detail task UUID = %q, want cleared", m.currentTaskDetailUUID)
	}
	if m.currentTaskDetailFallbackID != 0 {
		t.Fatalf("current detail fallback ID = %d, want 0", m.currentTaskDetailFallbackID)
	}
	if got := m.renderTaskDetail(); got != "No task selected" {
		t.Fatalf("rendered detail = %q, want no task selected", got)
	}
}

func TestZeroValueModelTaskwarriorClientFailsFast(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected zero-value Model taskwarrior client access to panic")
		}
		want := "ui.Model Taskwarrior client is nil; use ui.New or ui.NewWithTaskwarrior"
		if got := fmt.Sprint(r); got != want {
			t.Fatalf("panic = %q, want %q", got, want)
		}
	}()

	var m Model
	_ = m.taskwarriorClient()
}

func TestFakeTaskwarriorFailsFastOnUnexpectedCalls(t *testing.T) {
	fake := &fakeTaskwarrior{}

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected unexpected fake call to panic")
		}
		if got, want := fmt.Sprint(r), "unexpected fake Taskwarrior call: StartContext"; got != want {
			t.Fatalf("panic = %q, want %q", got, want)
		}
	}()

	_ = fake.StartContext(context.Background(), "task-uuid")
}

func TestAnnotateHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	annoFile := filepath.Join(tmp, "anno.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"annotations\":[]}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"x\" ] && [ \"$2\" = \"annotate\" ]; then\n" +
		"  echo \"$3\" > " + annoFile + "\n" +
		"  exit 0\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mp := &m // Get pointer to model
	mv, _ := mp.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	mp = mv.(*Model)
	var cmd tea.Cmd
	for _, r := range "note" {
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		mp = mv.(*Model)
	}
	mv, cmd = mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mp = mv.(*Model)
	drainCmds(t, mp, cmd)

	data, err := os.ReadFile(annoFile)
	if err != nil {
		t.Fatalf("read ann: %v", err)
	}

	if strings.TrimSpace(string(data)) != "note" {
		t.Fatalf("annotation not recorded: %q", data)
	}
}

func TestToggleCompactView(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d1\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"project\":\"home\",\"tags\":[]}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"y\",\"description\":\"d2\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"project\":\"work\",\"tags\":[]}'\n" +
		"  exit 0\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if got := len(m.tbl.Columns()); got != 9 {
		t.Fatalf("default columns = %d, want 9", got)
	}

	// Toggle to compact view; this used to panic because renderRow iterated
	// stale 10-cell rows against the new 4-column slice.
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	m = *mv.(*Model)
	if got := len(m.tbl.Columns()); got != 4 {
		t.Fatalf("compact columns = %d, want 4", got)
	}
	if got, want := len(m.tbl.Rows()[0]), 4; got != want {
		t.Fatalf("compact row cell count = %d, want %d", got, want)
	}
	if !m.compactView {
		t.Fatalf("compactView flag not set")
	}

	// Toggle back to full view.
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	m = *mv.(*Model)
	if got := len(m.tbl.Columns()); got != 9 {
		t.Fatalf("restored columns = %d, want 9", got)
	}
	if got, want := len(m.tbl.Rows()[0]), 9; got != want {
		t.Fatalf("restored row cell count = %d, want %d", got, want)
	}
	if m.compactView {
		t.Fatalf("compactView flag not cleared")
	}
}

func TestColumnWidthsAreLimitedInNormalAndCompactViews(t *testing.T) {
	m := Model{
		tasks: []task.Task{{
			Project: "project-name-that-is-too-long",
			Recur:   "recurrence-that-is-too-long",
			Tags:    []string{"tag-name-that-is-too-long"},
		}},
	}
	m.tbl.SetWidth(80)

	for _, compact := range []bool{false, true} {
		m.compactView = compact
		m.computeColumnWidths()
		for _, col := range m.buildColumns() {
			if col.Title == "Description" {
				continue
			}
			if col.Width > maxColumnWidth {
				t.Errorf("compact=%t column %q width = %d, want at most %d", compact, col.Title, col.Width, maxColumnWidth)
			}
		}
		if m.projWidth != maxColumnWidth {
			t.Errorf("compact=%t project width = %d, want %d", compact, m.projWidth, maxColumnWidth)
		}
		if m.descWidth <= maxColumnWidth {
			t.Errorf("compact=%t description width = %d, want flexible width greater than %d", compact, m.descWidth, maxColumnWidth)
		}
	}

	m.tasks[0].Project = "日本語日本語"
	m.computeColumnWidths()
	if got, want := m.projWidth, 12; got != want {
		t.Errorf("wide project width = %d, want terminal width %d", got, want)
	}
}

func TestColumnValuesRespectMaximumRenderedWidth(t *testing.T) {
	tests := []struct {
		name    string
		project string
		want    string
	}{
		{name: "at limit", project: "123456789012345", want: "123456789012345"},
		{name: "over limit", project: "project-name-that-is-too-long", want: "project-name-t…"},
		{name: "wide characters", project: "日本語日本語日本語", want: "日本語日本語日…"},
		{name: "ANSI styled", project: "\x1b[31m1234567890123456\x1b[0m", want: "12345678901234…"},
	}
	for _, tt := range tests {
		for _, compact := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/compact=%t", tt.name, compact), func(t *testing.T) {
				m := Model{
					compactView: compact,
					tasks: []task.Task{{
						ID:          1,
						Project:     tt.project,
						Description: "description-content-is-not-capped",
					}},
				}
				m.tbl.SetWidth(80)
				m.computeColumnWidths()
				rows := m.buildTaskRows(m.tasks)
				m.newTable(rows)
				m.tbl.SetWidth(80)
				m.tbl.SetHeight(10)

				rendered := m.tbl.View()
				stripped := ansi.Strip(rendered)
				if !strings.Contains(stripped, tt.want) {
					t.Fatalf("rendered table does not contain %q: %q", tt.want, stripped)
				}
				if !strings.Contains(stripped, "description-cont") {
					t.Fatalf("description was capped at %d cells: %q", maxColumnWidth, stripped)
				}
				projectColumn := m.tbl.Columns()[m.logicalToDisplay(colProject)]
				if projectColumn.Width > maxColumnWidth {
					t.Fatalf("rendered project column width = %d, want at most %d", projectColumn.Width, maxColumnWidth)
				}
				if tt.name == "ANSI styled" && !strings.Contains(rendered, "\x1b[31m") {
					t.Fatal("rendered ANSI-styled value lost its red SGR sequence")
				}
			})
		}
	}
}

// TestShowTaskDetailWorksInCompactView is a regression test: the compact view
// omits the dedicated ID column, so resolving the selected task by reading
// table cell index 1 returned the project string instead of an ID and every
// hotkey that needs the selected ID (e.g. "enter" to open the detail view)
// silently failed. The ID must come from the cursor's task, not a cell.
func TestShowTaskDetailWorksInCompactView(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "fake-1", Description: "compact detail", Status: "pending", Project: "home"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	// Switch to the compact (Pri, Project, Description, Urg) view — no ID column.
	mv, _ := (&m).handleToggleCompactView()
	m = *mv.(*Model)
	if !m.compactView {
		t.Fatalf("compactView flag not set")
	}
	if got := len(m.tbl.Columns()); got != 4 {
		t.Fatalf("compact columns = %d, want 4", got)
	}

	// "enter" must still open the detail view for the selected task.
	mv, _ = (&m).handleShowTaskDetail()
	m = *mv.(*Model)
	if !m.showTaskDetail {
		t.Fatalf("detail view was not shown from compact view")
	}
	if got := m.renderTaskDetail(); !strings.Contains(got, "compact detail") {
		t.Fatalf("rendered detail %q does not include the task description", got)
	}
}

func TestFormatDueUsesCalendarDayLabels(t *testing.T) {
	loc, now := useSofiaLocalTime(t)

	m := Model{theme: DefaultTheme()}
	tests := []struct {
		name    string
		due     string
		want    string
		overdue bool
	}{
		{
			name:    "taskwarrior date-only yesterday",
			due:     taskwarriorDateOnlyDue(now, loc, -1),
			want:    "yesterday",
			overdue: true,
		},
		{
			name: "taskwarrior date-only today",
			due:  taskwarriorDateOnlyDue(now, loc, 0),
			want: "today",
		},
		{
			name: "taskwarrior date-only tomorrow",
			due:  taskwarriorDateOnlyDue(now, loc, 1),
			want: "tomorrow",
		},
		{
			name: "taskwarrior date-only future day count",
			due:  taskwarriorDateOnlyDue(now, loc, 3),
			want: "3d",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rendered := m.formatDue(tt.due, 12)
			got := strings.TrimSpace(ansi.Strip(rendered))
			skipIfLocalDateChanged(t, loc, now)
			if got != tt.want {
				t.Fatalf("formatDue() = %q, want %q", got, tt.want)
			}
			hasStyle := rendered != ansi.Strip(rendered)
			if hasStyle != tt.overdue {
				t.Fatalf("formatDue() styled = %t, want overdue styling %t; rendered %q", hasStyle, tt.overdue, rendered)
			}
		})
	}
}

func TestReplaceAnnotationHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	annoFile := filepath.Join(tmp, "anno.txt")
	logFile := filepath.Join(tmp, "log.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"annotations\":[{\"entry\":\"\",\"description\":\"old\"}]}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" >> " + logFile + "\n" +
		"if [ \"$1\" = \"x\" ] && [ \"$2\" = \"annotate\" ]; then\n" +
		"  echo \"$3\" > " + annoFile + "\n" +
		"  exit 0\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'A', Text: "A"})
	m = *mv.(*Model)
	for _, r := range "new" {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(annoFile)
	if err != nil {
		t.Fatalf("read ann: %v", err)
	}

	if strings.TrimSpace(string(data)) != "new" {
		t.Fatalf("annotation not recorded: %q", data)
	}

	logData, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}

	if !strings.Contains(string(logData), "denotate") {
		t.Fatalf("denotate not called: %s", logData)
	}
}

func TestHandleDescEditDoneUpdatesDescriptionAndRemovesTempFile(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"old description\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"printf '%s\\n' \"$@\" >> " + logFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.showTaskDetail = true
	m.currentTaskDetailUUID = "x"
	m.detailDescEditing = true

	tempFile := filepath.Join(tmp, "desc.txt")
	if err := os.WriteFile(tempFile, []byte("updated description\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mv, cmd := (&m).handleDescEditDone(descEditDoneMsg{tempFile: tempFile})
	m = *mv.(*Model)

	if m.detailDescEditing {
		t.Fatalf("description editor state was not cleared")
	}
	if cmd == nil {
		t.Fatalf("handleDescEditDone did not return a reload command")
	}
	if _, err := os.Stat(tempFile); !os.IsNotExist(err) {
		t.Fatalf("temp file still exists after handler: %v", err)
	}

	drainCmds(t, &m, cmd)

	logData, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(logData), "x\nmodify\ndescription:updated description") {
		t.Fatalf("description update did not reach task command: %s", logData)
	}
}

func TestEditDescriptionCmdPreparesLaunchWithoutRunningEditor(t *testing.T) {
	tmp := t.TempDir()
	editorLog := filepath.Join(tmp, "editor.log")
	editorPath := filepath.Join(tmp, "editor")
	editorScript := "#!/bin/sh\n" +
		"printf ran > " + editorLog + "\n"
	if err := os.WriteFile(editorPath, []byte(editorScript), 0o755); err != nil {
		t.Fatal(err)
	}

	origEditor := os.Getenv("EDITOR")
	_ = os.Setenv("EDITOR", editorPath)
	t.Cleanup(func() { _ = os.Setenv("EDITOR", origEditor) })

	cmd := editDescriptionCmd("old description")
	msg := cmd()

	launchMsg, ok := msg.(descEditLaunchMsg)
	if !ok {
		t.Fatalf("editDescriptionCmd returned %T, want descEditLaunchMsg", msg)
	}
	defer func() { _ = os.Remove(launchMsg.tempFile) }()

	if _, err := os.Stat(editorLog); !os.IsNotExist(err) {
		t.Fatalf("editor was run during temp-file preparation: %v", err)
	}

	content, err := os.ReadFile(launchMsg.tempFile)
	if err != nil {
		t.Fatalf("read temp description: %v", err)
	}
	if string(content) != "old description" {
		t.Fatalf("temp description = %q, want %q", content, "old description")
	}

	m := Model{}
	_, launchCmd := (&m).Update(launchMsg)
	if launchCmd == nil {
		t.Fatalf("descEditLaunchMsg did not return an editor launch command")
	}
}

func TestPrepareDescriptionTempFileRemovesTempFileOnWriteError(t *testing.T) {
	tmp := t.TempDir()
	tempFile := filepath.Join(tmp, "desc.txt")
	if err := os.WriteFile(tempFile, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	path, err := prepareDescriptionTempFile("updated description", func() (descriptionTempFile, error) {
		return &failingDescriptionTempFile{path: tempFile}, nil
	})
	if err == nil {
		t.Fatalf("prepareDescriptionTempFile succeeded unexpectedly: %q", path)
	}
	if path != "" {
		t.Fatalf("expected empty path on error, got %q", path)
	}
	if _, statErr := os.Stat(tempFile); !os.IsNotExist(statErr) {
		t.Fatalf("temp file still exists after write error: %v", statErr)
	}
}

func TestHandleDescEditDoneRemovesTempFileOnEditorError(t *testing.T) {
	tmp := t.TempDir()
	tempFile := filepath.Join(tmp, "desc.txt")
	if err := os.WriteFile(tempFile, []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := Model{detailEditState: detailEditState{detailDescEditing: true}}
	mv, cmd := (&m).handleDescEditDone(descEditDoneMsg{
		err:      fmt.Errorf("editor failed"),
		tempFile: tempFile,
	})
	m = *mv.(*Model)

	if m.detailDescEditing {
		t.Fatalf("description editor state was not cleared after error")
	}
	if cmd == nil {
		t.Fatalf("error path did not return a status-clear command")
	}
	if _, err := os.Stat(tempFile); !os.IsNotExist(err) {
		t.Fatalf("temp file still exists after error path: %v", err)
	}
	if !strings.Contains(m.statusMsg, "Edit error: editor failed") {
		t.Fatalf("unexpected status message: %q", m.statusMsg)
	}
}

type failingDescriptionTempFile struct {
	path string
}

func (f *failingDescriptionTempFile) Name() string {
	return f.path
}

func (f *failingDescriptionTempFile) WriteString(string) (int, error) {
	return 0, fmt.Errorf("write failed")
}

func (f *failingDescriptionTempFile) Close() error {
	return nil
}

func TestHandleFilterModeReportsReloadError(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	failFlag := filepath.Join(tmp, "fail-reload")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  if [ -f " + failFlag + " ]; then\n" +
		"    echo 'reload failed' >&2\n" +
		"    exit 42\n" +
		"  fi\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"annotations\":[]}'\n" +
		"  exit 0\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := os.WriteFile(failFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.filterEditing = true
	m.filterInput.SetValue("project:alpha")

	mv, cmd := (&m).handleFilterMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	// Edit mode exits immediately on Enter; the reload runs asynchronously.
	if m.filterEditing {
		t.Fatalf("filter editing was not cleared after commit")
	}
	if cmd == nil {
		t.Fatalf("filter commit did not return a reload command")
	}
	if got := len(m.filters); got != 1 {
		t.Fatalf("filters were not applied before the reload: %#v", m.filters)
	}

	drainCmds(t, &m, cmd)

	// The reload failed, so the previous (empty) filter set is restored.
	if got := len(m.filters); got != 0 {
		t.Fatalf("filters were not rolled back after reload failure: %#v", m.filters)
	}
	if got := m.statusMsg; got != "Error: filter error: exit status 42: reload failed" {
		t.Fatalf("unexpected status message: %q", got)
	}
}

func TestDoneHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	doneFile := filepath.Join(tmp, "done.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + doneFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// d submits the done job at once; draining runs it, the blink and the
	// confirming reload.
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(doneFile)
	if err != nil {
		t.Fatalf("read done: %v", err)
	}

	if strings.TrimSpace(string(data)) != "x done" {
		t.Fatalf("done not called: %q", data)
	}
}

func TestUndoHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %s\n", logFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, doneCmd := (&m).Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = *mv.(*Model)
	drainCmds(t, &m, doneCmd)
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: 'U', Text: "U"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("undo should return async cmd")
	}
	msg := cmd()
	mv, _ = (&m).Update(msg)
	m = *mv.(*Model)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least two commands, got %d", len(lines))
	}
	if lines[0] != "x done" {
		t.Fatalf("done not called: %q", lines[0])
	}
	if lines[1] != "x modify status:pending" {
		t.Fatalf("undo not called: %q", lines[1])
	}
}

func TestDeleteHotkeyUndo(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %s\n", logFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'D', Text: "D"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("delete should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'U', Text: "U"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("undo should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least two commands, got %d", len(lines))
	}
	if lines[0] != "x modify status:deleted" {
		t.Fatalf("delete not called: %q", lines[0])
	}
	if lines[1] != "x modify status:pending" {
		t.Fatalf("undo delete not called: %q", lines[1])
	}
}

func TestDeleteRecurringHotkeyUndo(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if [ \"$1\" = \"(parent or parent:parent)\" ] && [ \"$2\" = \"status.any:\" ] && [ \"$3\" = \"export\" ]; then\n"+
		"  echo '{\"id\":0,\"uuid\":\"parent\",\"description\":\"template\",\"status\":\"recurring\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  echo '{\"id\":1,\"uuid\":\"child\",\"parent\":\"parent\",\"description\":\"child\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  echo '{\"id\":2,\"uuid\":\"future\",\"parent\":\"parent\",\"description\":\"future\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"child\",\"parent\":\"parent\",\"description\":\"child\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %s\n", logFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'D', Text: "D"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("delete should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'U', Text: "U"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("undo should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"child modify status:deleted",
		"future modify status:deleted",
		"parent modify status:deleted",
		"child modify status:pending",
		"future modify status:pending",
		"parent modify status:recurring",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("unexpected commands:\ngot  %#v\nwant %#v", lines, want)
	}
}

func TestDeleteRecurringRollsBackCompletedDeletesAfterContextDeadline(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if [ \"$1\" = \"(parent or parent:parent)\" ] && [ \"$2\" = \"status.any:\" ] && [ \"$3\" = \"export\" ]; then\n"+
		"  echo '{\"id\":0,\"uuid\":\"parent\",\"description\":\"template\",\"status\":\"recurring\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  echo '{\"id\":1,\"uuid\":\"child\",\"parent\":\"parent\",\"description\":\"child\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %q\n"+
		"if [ \"$1\" = \"parent\" ] && [ \"$2\" = \"modify\" ] && [ \"$3\" = \"status:deleted\" ]; then\n"+
		"  sleep 10\n"+
		"fi\n", logFile)
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	quitCtx, cancelQuit := context.WithCancel(context.Background())
	defer cancelQuit()
	// The deadline needs enough headroom for the recurring-series export and
	// the first delete to start even under load: a 100ms budget could expire
	// during the export alone, before any delete (and therefore any rollback
	// logging) ever ran. The 10s parent-delete sleep is killed at the
	// deadline either way.
	opCtx, cancelOp := context.WithTimeout(quitCtx, time.Second)
	defer cancelOp()

	tw := task.NewTaskwarrior()
	restores, recurring, err := deleteSeries(opCtx, quitCtx, tw, task.Task{
		ID:          1,
		UUID:        "child",
		Parent:      "parent",
		Description: "child",
		Status:      "pending",
		Recur:       "daily",
		RType:       "periodic",
	})
	if err == nil {
		t.Fatal("deleteSeries returned nil error; want context deadline error")
	}
	if !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("error = %q, want context deadline exceeded", err)
	}
	if restores != nil || !recurring {
		t.Fatalf("delete result = (%v, %v), want (nil, true)", restores, recurring)
	}

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"child modify status:deleted",
		"parent modify status:deleted",
		"child modify status:pending",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("unexpected commands:\ngot  %#v\nwant %#v", lines, want)
	}
}

func TestDeleteRecurringReportsRollbackFailure(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if [ \"$1\" = \"(parent or parent:parent)\" ] && [ \"$2\" = \"status.any:\" ] && [ \"$3\" = \"export\" ]; then\n"+
		"  echo '{\"id\":0,\"uuid\":\"parent\",\"description\":\"template\",\"status\":\"recurring\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  echo '{\"id\":1,\"uuid\":\"child\",\"parent\":\"parent\",\"description\":\"child\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0,\"recur\":\"daily\",\"rtype\":\"periodic\"}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %q\n"+
		"if [ \"$1\" = \"parent\" ] && [ \"$2\" = \"modify\" ] && [ \"$3\" = \"status:deleted\" ]; then\n"+
		"  echo delete failed >&2\n"+
		"  exit 2\n"+
		"fi\n"+
		"if [ \"$1\" = \"child\" ] && [ \"$2\" = \"modify\" ] && [ \"$3\" = \"status:pending\" ]; then\n"+
		"  echo rollback failed >&2\n"+
		"  exit 3\n"+
		"fi\n", logFile)
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	tw := task.NewTaskwarrior()
	restores, recurring, err := deleteSeries(context.Background(), context.Background(), tw, task.Task{
		ID:          1,
		UUID:        "child",
		Parent:      "parent",
		Description: "child",
		Status:      "pending",
		Recur:       "daily",
		RType:       "periodic",
	})
	if err == nil {
		t.Fatal("deleteSeries returned nil error; want rollback failure")
	}
	if !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("error = %q, want rollback failure detail", err)
	}
	if !strings.Contains(err.Error(), "restoring task child to pending") {
		t.Fatalf("error = %q, want failed restore context", err)
	}
	if restores != nil || !recurring {
		t.Fatalf("delete result = (%v, %v), want (nil, true)", restores, recurring)
	}
}

func TestDeleteHotkeyInUltraMode(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %s\n", logFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'D', Text: "D"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatal("ultra delete should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "x modify status:deleted" {
		t.Fatalf("ultra delete not called: %q", got)
	}
}

func TestDeleteHotkeyInDetailMode(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo \"$@\" >> %s\n", logFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if !m.showTaskDetail {
		t.Fatalf("enter did not open detail mode")
	}
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'D', Text: "D"})
	m = *mv.(*Model)
	if m.showTaskDetail {
		t.Fatalf("delete did not close detail mode")
	}
	if cmd == nil {
		t.Fatal("detail delete should return async cmd")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "x modify status:deleted" {
		t.Fatalf("detail delete not called: %q", got)
	}
}

func TestOpenURLHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	openFile := filepath.Join(tmp, "open.txt")
	browserPath := filepath.Join(tmp, "browser")

	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"see https://example.com\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}

	browserScript := "#!/bin/sh\n" +
		"echo $1 > " + openFile + "\n"
	if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, browserPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatalf("open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)

	msg := cmd()
	done, ok := msg.(openURLDoneMsg)
	if !ok {
		t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
	}
	if done.err != nil {
		t.Fatalf("open URL command failed: %v", done.err)
	}
	mv, cmd = (&m).Update(done)
	if cmd == nil {
		t.Fatalf("successful open URL did not start blink")
	}
	m = *mv.(*Model)

	if !waitForFile(openFile, 2*time.Second) {
		t.Fatalf("browser file was not written")
	}
	data, err := os.ReadFile(openFile)
	if err != nil {
		t.Fatalf("read open: %v", err)
	}
	if strings.TrimSpace(string(data)) != "https://example.com" {
		t.Fatalf("browser not called with url: %q", data)
	}
}

// TestFindTaskURLWithQueryString covers the "o" hotkey's URL extraction for
// URLs containing a "?" query string, in the three places a URL can appear:
// mid-sentence in the description, as the entire description, and only in an
// annotation. Regression test for a report that the "o" key silently did
// nothing for URLs with a query string; extensive manual testing (mocked
// export, real taskwarrior, and the compiled binary) could not reproduce a
// failure, so this locks in the currently-correct behavior.
func TestFindTaskURLWithQueryString(t *testing.T) {
	const want = "https://github.com/bjarneo/ku?ref=terminaltrove"

	tests := []struct {
		name string
		task task.Task
		want string
	}{
		{
			name: "query string mid-sentence",
			task: task.Task{Description: "see " + want + " for details"},
			want: want,
		},
		{
			name: "query string is the entire description",
			task: task.Task{Description: want},
			want: want,
		},
		{
			name: "query string with multiple params joined by &",
			task: task.Task{Description: "see " + want + "&x=1 for details"},
			want: want + "&x=1",
		},
		{
			name: "url only in an annotation",
			task: task.Task{
				Description: "no url here",
				Annotations: []task.Annotation{{Description: want}},
			},
			want: want,
		},
		{
			name: "no url present",
			task: task.Task{Description: "just a description with a ? in it, no url"},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := findTaskURL(&tt.task); got != tt.want {
				t.Fatalf("findTaskURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestOpenURLHotkeyWithQueryString is the end-to-end counterpart of
// TestFindTaskURLWithQueryString: it drives the "o" hotkey through Update()
// exactly like TestOpenURLHotkey, but with a URL containing a "?" query
// string (the shape reported as broken).
func TestOpenURLHotkeyWithQueryString(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	openFile := filepath.Join(tmp, "open.txt")
	browserPath := filepath.Join(tmp, "browser")

	const url = "https://github.com/bjarneo/ku?ref=terminaltrove"
	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"see " + url + "\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}

	browserScript := "#!/bin/sh\n" +
		"echo $1 > " + openFile + "\n"
	if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, browserPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatalf("open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)

	msg := cmd()
	done, ok := msg.(openURLDoneMsg)
	if !ok {
		t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
	}
	if done.err != nil {
		t.Fatalf("open URL command failed: %v", done.err)
	}
	mv, cmd = (&m).Update(done)
	if cmd == nil {
		t.Fatalf("successful open URL did not start blink")
	}
	m = *mv.(*Model)

	if !waitForFile(openFile, 2*time.Second) {
		t.Fatalf("browser file was not written")
	}
	data, err := os.ReadFile(openFile)
	if err != nil {
		t.Fatalf("read open: %v", err)
	}
	if strings.TrimSpace(string(data)) != url {
		t.Fatalf("browser not called with url: %q", data)
	}
}

// TestOpenHotkeyMatrix covers the "o" hotkey across normal, detail, and ultra
// views for URLs and @file references living in either the description or an
// annotation. URL cases run the returned command; @file cases only assert a
// non-nil tea.ExecProcess cmd (running it would suspend the TUI).
func TestOpenHotkeyMatrix(t *testing.T) {
	const exampleURL = "https://example.com/matrix"

	type kind int
	const (
		kindURL kind = iota
		kindFile
	)

	type view int
	const (
		viewNormal view = iota
		viewDetail
		viewUltra
	)

	type loc int
	const (
		locDescription loc = iota
		locAnnotation
	)

	for _, tc := range []struct {
		name string
		view view
		kind kind
		loc  loc
	}{
		{"normal url description", viewNormal, kindURL, locDescription},
		{"normal url annotation", viewNormal, kindURL, locAnnotation},
		{"normal file description", viewNormal, kindFile, locDescription},
		{"normal file annotation", viewNormal, kindFile, locAnnotation},
		{"detail url description", viewDetail, kindURL, locDescription},
		{"detail url annotation", viewDetail, kindURL, locAnnotation},
		{"detail file description", viewDetail, kindFile, locDescription},
		{"detail file annotation", viewDetail, kindFile, locAnnotation},
		{"ultra url description", viewUltra, kindURL, locDescription},
		{"ultra url annotation", viewUltra, kindURL, locAnnotation},
		{"ultra file description", viewUltra, kindFile, locDescription},
		{"ultra file annotation", viewUltra, kindFile, locAnnotation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			taskPath := filepath.Join(tmp, "task")
			browserPath := filepath.Join(tmp, "browser")
			openLog := filepath.Join(tmp, "open.txt")
			notePath := filepath.Join(tmp, "note.md")
			if err := os.WriteFile(notePath, []byte("notes"), 0o644); err != nil {
				t.Fatal(err)
			}

			desc := "plain task"
			annJSON := "[]"
			switch {
			case tc.kind == kindURL && tc.loc == locDescription:
				desc = "see " + exampleURL
			case tc.kind == kindURL && tc.loc == locAnnotation:
				annJSON = `[{"entry":"","description":"see ` + exampleURL + `"}]`
			case tc.kind == kindFile && tc.loc == locDescription:
				desc = "edit @" + notePath
			case tc.kind == kindFile && tc.loc == locAnnotation:
				annJSON = `[{"entry":"","description":"@` + notePath + `"}]`
			}

			taskJSON := fmt.Sprintf(
				`{"id":1,"uuid":"1","description":%q,"status":"pending","entry":"","priority":"","urgency":0,"annotations":%s}`,
				desc, annJSON,
			)
			taskScript := "#!/bin/sh\n" +
				"if echo \"$@\" | grep -q export; then\n" +
				"  cat <<'EOF'\n" + taskJSON + "\nEOF\n" +
				"  exit 0\n" +
				"fi\n"
			if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
				t.Fatal(err)
			}
			browserScript := "#!/bin/sh\n" +
				"echo \"$1\" > " + openLog + "\n"
			if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
				t.Fatal(err)
			}
			setupEnv(t, taskPath)

			m, err := New(nil, browserPath)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if len(m.tasks) == 0 {
				t.Fatal("expected at least one loaded task")
			}

			switch tc.view {
			case viewDetail:
				m.showTaskDetail = true
				m.setCurrentTaskDetail(&m.tasks[0])
			case viewUltra:
				m.showUltra = true
				m.ultraCursor = 0
				m.tbl.SetCursor(0)
			}

			mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
			if cmd == nil {
				t.Fatalf("o returned no command")
			}
			m = *mv.(*Model)

			if tc.kind == kindFile {
				// tea.ExecProcess — do not invoke in tests.
				return
			}

			msg := cmd()
			done, ok := msg.(openURLDoneMsg)
			if !ok {
				t.Fatalf("open command returned %T, want openURLDoneMsg", msg)
			}
			if done.err != nil {
				t.Fatalf("open URL failed: %v", done.err)
			}
			if !waitForFile(openLog, 2*time.Second) {
				t.Fatal("browser log was not written")
			}
			data, err := os.ReadFile(openLog)
			if err != nil {
				t.Fatalf("read open log: %v", err)
			}
			if strings.TrimSpace(string(data)) != exampleURL {
				t.Fatalf("browser got %q, want %q", data, exampleURL)
			}
		})
	}
}

func TestDueDateHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	dueFile := filepath.Join(tmp, "due.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + dueFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = *mv.(*Model)
	for i := 0; i < 3; i++ {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: tea.KeyRight})
		m = *mv.(*Model)
	}
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(dueFile)
	if err != nil {
		t.Fatalf("read due: %v", err)
	}

	want := "x modify due:" + time.Now().AddDate(0, 0, 3).Format("2006-01-02")
	if strings.TrimSpace(string(data)) != want {
		t.Fatalf("due not set: %q", data)
	}
}

func TestRandomDueDateHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	dueFile := filepath.Join(tmp, "due.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + dueFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(dueFile)
	if err != nil {
		t.Fatalf("read due: %v", err)
	}

	parts := strings.Split(strings.TrimSpace(string(data)), " ")
	if len(parts) != 3 {
		t.Fatalf("unexpected command: %q", data)
	}
	dueStr := strings.TrimPrefix(parts[2], "due:")
	dueTime, err := time.ParseInLocation("2006-01-02", dueStr, time.Local)
	if err != nil {
		t.Fatalf("parse due: %v", err)
	}
	// Compare calendar dates: the random offset is 7-37 whole days, so the
	// due date is 7-37 midnights from today. Wall-clock subtraction truncates
	// partial days (and DST can shift an hour), so round to the nearest day.
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	days := int(dueTime.Sub(today).Round(24*time.Hour).Hours() / 24)
	if days < 7 || days > 37 {
		t.Fatalf("due date out of range: %d", days)
	}
}

func TestRecurrenceHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	recFile := filepath.Join(tmp, "recur.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + recFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	m = *mv.(*Model)
	for _, r := range "daily" {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read recur: %v", err)
	}

	if strings.TrimSpace(string(data)) != "x modify recur:daily" {
		t.Fatalf("recur not set: %q", data)
	}
}

func TestRecurringSeriesRecurrenceHotkey(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 7, UUID: "child", Parent: "root", Description: "child", Status: "pending", Recur: "daily", RType: "periodic"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).Update(ctrlRKey())
	m = *mv.(*Model)
	if !m.recurEditing {
		t.Fatalf("recurring series recurrence edit was not activated")
	}
	if !m.recurSeries {
		t.Fatalf("recurrence edit is not marked as series scoped")
	}
	if m.recurRoot != "root" {
		t.Fatalf("recurring root = %q, want root", m.recurRoot)
	}
	m.recurInput.SetValue("weekly")

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	want := []fakeSeriesRecurrenceChange{{rootUUID: "root", rec: "weekly"}}
	if !reflect.DeepEqual(fake.seriesRecurrences, want) {
		t.Fatalf("series recurrence changes = %#v, want %#v", fake.seriesRecurrences, want)
	}
	if len(fake.recurrences) != 0 {
		t.Fatalf("single recurrence changes = %#v, want none", fake.recurrences)
	}
	if m.recurSeries || m.recurRoot != "" {
		t.Fatalf("series recurrence state not reset: series=%v root=%q", m.recurSeries, m.recurRoot)
	}
}

func TestRecurringSeriesRecurrenceEscExitsAndResetsSeriesState(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 7, UUID: "child", Parent: "root", Description: "child", Status: "pending", Recur: "daily", RType: "periodic"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).Update(ctrlRKey())
	m = *mv.(*Model)
	if !m.recurEditing || !m.recurSeries || m.recurRoot != "root" {
		t.Fatalf("series edit not active: editing=%v series=%v root=%q", m.recurEditing, m.recurSeries, m.recurRoot)
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = *mv.(*Model)

	if m.recurEditing {
		t.Fatalf("esc did not exit recurrence editing")
	}
	if m.recurSeries || m.recurRoot != "" {
		t.Fatalf("series state not reset on esc: series=%v root=%q", m.recurSeries, m.recurRoot)
	}
	if len(fake.seriesRecurrences) != 0 {
		t.Fatalf("esc committed a series update: %#v", fake.seriesRecurrences)
	}
}

func TestRecurringSeriesRecurrenceFailurePreservesErrorCommand(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 7, UUID: "child", Parent: "root", Description: "child", Status: "pending", Recur: "daily", RType: "periodic"},
		},
		setSeriesRecurrenceErr: errors.New("series failed"),
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).Update(ctrlRKey())
	m = *mv.(*Model)
	m.recurInput.SetValue("weekly")

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	// Edit mode exits immediately on Enter; the mutation runs asynchronously
	// and the error is surfaced by the DoneMsg.
	if cmd == nil {
		t.Fatalf("expected async mutation command")
	}
	if m.recurEditing {
		t.Fatalf("recurrence input should exit edit mode on commit")
	}
	drainCmds(t, &m, cmd)
	if !strings.Contains(m.statusMsg, "series failed") {
		t.Fatalf("statusMsg = %q, want recurrence error", m.statusMsg)
	}
}

func TestRecurringSeriesRecurrenceFailureKeepsTimedErrorWhenBlinkDisabled(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 7, UUID: "child", Parent: "root", Description: "child", Status: "pending", Recur: "daily", RType: "periodic"},
		},
		setSeriesRecurrenceErr: errors.New("series failed"),
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	m.blinkEnabled = false

	mv, _ := (&m).Update(ctrlRKey())
	m = *mv.(*Model)
	m.recurInput.SetValue("weekly")

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	if cmd == nil {
		t.Fatalf("expected async mutation command when blink is disabled")
	}
	drainCmds(t, &m, cmd)
	if !strings.Contains(m.statusMsg, "series failed") {
		t.Fatalf("statusMsg = %q, want recurrence error", m.statusMsg)
	}
}

func TestRecurringSeriesRecurrenceHotkeyInDetailMode(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 7, UUID: "child", Parent: "root", Description: "child", Status: "pending", Recur: "daily", RType: "periodic"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if !m.showTaskDetail {
		t.Fatalf("enter did not open detail mode")
	}

	mv, _ = (&m).Update(ctrlRKey())
	m = *mv.(*Model)

	if !m.recurEditing {
		t.Fatalf("detail ctrl+r did not activate recurrence editing")
	}
	if !m.recurSeries {
		t.Fatalf("detail ctrl+r did not mark recurrence edit as series scoped")
	}
	if m.recurRoot != "root" {
		t.Fatalf("recurring root = %q, want root", m.recurRoot)
	}
	if m.recurInput.Value() != "daily" {
		t.Fatalf("recur input = %q, want daily", m.recurInput.Value())
	}
}

func TestRecurringSeriesRecurrenceHotkeyRejectsNonRecurringTask(t *testing.T) {
	fake := &fakeTaskwarrior{
		tasks: []task.Task{
			{ID: 1, UUID: "single", Description: "single", Status: "pending"},
		},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}

	mv, _ := (&m).Update(ctrlRKey())
	m = *mv.(*Model)

	if m.recurEditing {
		t.Fatalf("recurrence edit activated for non-recurring task")
	}
	if len(fake.seriesRecurrences) != 0 {
		t.Fatalf("series recurrence changes = %#v, want none", fake.seriesRecurrences)
	}
	if got, want := m.statusMsg, "Selected task is not recurring; use R to edit this task"; got != want {
		t.Fatalf("statusMsg = %q, want %q", got, want)
	}
}

func TestHandleRecurrenceModeDetailBlinkTargetsRecurField(t *testing.T) {
	m := newRecurrenceDetailModel(t, "")

	m.showTaskDetail = true
	m.setCurrentTaskDetail(&m.tasks[0])
	current := m.currentDetailTask()
	m.activateRecurEdit(current.ID, taskAddress(*current), current.Recur)
	m.recurInput.SetValue("daily")

	mv, cmd := (&m).handleRecurrenceMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	if cmd == nil {
		t.Fatalf("recurrence edit did not start an async mutation command")
	}
	// Stop at the DoneMsg: draining would run the blink animation to
	// completion and clear the blink state under assertion.
	mv, _ = (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)
	current = m.currentDetailTask()
	if current == nil {
		t.Fatalf("current task detail was cleared")
	}
	if current.Recur != "daily" {
		t.Fatalf("current detail recurrence = %q, want daily", current.Recur)
	}
	if m.detailBlinkField != fieldRecur {
		t.Fatalf("detail blink field = %d, want recurrence field %d", m.detailBlinkField, fieldRecur)
	}
	if m.detailBlinkField == fieldEntry {
		t.Fatalf("detail blink targeted entry field %d, want recurrence field %d", fieldEntry, fieldRecur)
	}
	if m.blinkID != 0 {
		t.Fatalf("row blink started unexpectedly for task ID %d", m.blinkID)
	}
}

func TestHandleRecurrenceModeDetailFallsBackWhenRecurrenceRemoved(t *testing.T) {
	m := newRecurrenceDetailModel(t, "daily")

	m.showTaskDetail = true
	m.setCurrentTaskDetail(&m.tasks[0])
	m.detailBlinkField = -1
	current := m.currentDetailTask()
	m.activateRecurEdit(current.ID, taskAddress(*current), current.Recur)
	m.recurInput.SetValue("")

	mv, cmd := (&m).handleRecurrenceMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	if cmd == nil {
		t.Fatalf("recurrence removal did not start an async mutation command")
	}
	// Stop at the DoneMsg: draining would run the blink animation to
	// completion and clear the blink state under assertion.
	mv, _ = (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)
	current = m.currentDetailTask()
	if current == nil {
		t.Fatalf("current task detail was cleared")
	}
	if current.Recur != "" {
		t.Fatalf("current detail recurrence = %q, want empty", current.Recur)
	}
	if m.detailBlinkField == fieldRecur {
		t.Fatalf("detail blink targeted recurrence field after recurrence row was removed")
	}
	if m.blinkID != 1 {
		t.Fatalf("row blink ID = %d, want fallback task ID 1", m.blinkID)
	}
}

func newRecurrenceDetailModel(t *testing.T, initialRecur string) Model {
	t.Helper()

	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	stateFile := filepath.Join(tmp, "recur-state.txt")

	if initialRecur != "" {
		if err := os.WriteFile(stateFile, []byte(initialRecur), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	script := fmt.Sprintf(`#!/bin/sh
state=%q
if echo "$@" | grep -q export; then
  recur=""
  if [ -f "$state" ]; then
    recur=$(cat "$state")
  fi
  if [ -n "$recur" ]; then
    printf '{"id":1,"uuid":"x","description":"d","status":"pending","entry":"","priority":"","urgency":0,"recur":"%%s"}\n' "$recur"
  else
    printf '{"id":1,"uuid":"x","description":"d","status":"pending","entry":"","priority":"","urgency":0}\n'
  fi
  exit 0
fi
for arg in "$@"; do
  case "$arg" in
    recur:*)
      printf '%%s' "${arg#recur:}" > "$state"
      exit 0
      ;;
  esac
done
exit 0
`, stateFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", tmp+":"+origPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Setenv("PATH", origPath); err != nil {
			t.Errorf("restore PATH: %v", err)
		}
	})

	if err := os.Setenv("TASKDATA", tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("TASKRC", "/dev/null"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Unsetenv("TASKDATA"); err != nil {
			t.Errorf("unset TASKDATA: %v", err)
		}
		if err := os.Unsetenv("TASKRC"); err != nil {
			t.Errorf("unset TASKRC: %v", err)
		}
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(m.tasks) != 1 {
		t.Fatalf("loaded %d tasks, want 1", len(m.tasks))
	}
	return m
}

func TestPriorityHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	priFile := filepath.Join(tmp, "pri.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + priFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = *mv.(*Model)
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(priFile)
	if err != nil {
		t.Fatalf("read pri: %v", err)
	}

	if strings.TrimSpace(string(data)) != "x modify priority:H" {
		t.Fatalf("priority not set: %q", data)
	}
}

func TestAddHotkey(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	addFile := filepath.Join(tmp, "add.txt")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"$@\" > " + addFile + "\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: '+', Text: "+"})
	m = *mv.(*Model)
	for _, r := range "foo due:today" {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(addFile)
	if err != nil {
		t.Fatalf("read add: %v", err)
	}

	if strings.TrimSpace(string(data)) != "add foo due:today" {
		t.Fatalf("add not called: %q", data)
	}
}

func TestNavigationHotkeys(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d1\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"y\",\"description\":\"d2\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = *mv.(*Model)
	if m.tbl.Cursor() != 1 {
		t.Fatalf("down: got cursor %d", m.tbl.Cursor())
	}

	mp := &m
	mv, _ = mp.Update(tea.KeyPressMsg{Code: '0', Text: "0"})
	m = *mv.(*Model)
	if m.tbl.Cursor() != 0 {
		t.Fatalf("0 hotkey: expected 0 got %d", m.tbl.Cursor())
	}

	mp = &m
	mv, _ = mp.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = *mv.(*Model)
	if m.tbl.Cursor() != 1 {
		t.Fatalf("G hotkey: expected 1 got %d", m.tbl.Cursor())
	}
}

func TestToggleAgentFilter(t *testing.T) {
	tests := []struct {
		name   string
		input  []string
		expect []string
	}{
		{
			name:   "nil filter starts with agent",
			input:  nil,
			expect: []string{"+agent"},
		},
		{
			name:   "preserves unrelated filters",
			input:  []string{"project:home"},
			expect: []string{"project:home", "+agent"},
		},
		{
			name:   "switches +agent to -agent in place",
			input:  []string{"project:home", "+agent", "status:pending"},
			expect: []string{"project:home", "-agent", "status:pending"},
		},
		{
			name:   "switches -agent to +agent in place",
			input:  []string{"project:home", "-agent", "status:pending"},
			expect: []string{"project:home", "+agent", "status:pending"},
		},
		{
			name:   "preserves complex filter structure",
			input:  []string{"(", "project:home", "or", "project:work", ")", "+agent", "status:pending"},
			expect: []string{"(", "project:home", "or", "project:work", ")", "-agent", "status:pending"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := append([]string(nil), tc.input...)
			got := toggleAgentFilter(input)
			if !reflect.DeepEqual(got, tc.expect) {
				t.Fatalf("toggleAgentFilter(%v) = %v, want %v", tc.input, got, tc.expect)
			}
			if !reflect.DeepEqual(input, tc.input) {
				t.Fatalf("toggleAgentFilter mutated input: got %v want %v", input, tc.input)
			}
		})
	}
}

func TestAgentFilterHotkeyDefaultsToFour(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: '4', Text: "4"})
	m = *mv.(*Model)
	if !reflect.DeepEqual(m.filters, []string{"+agent"}) {
		t.Fatalf("4 did not toggle agent filter: %#v", m.filters)
	}
}

func TestAgentFilterHotkeyCanBeRebound(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := "#!/bin/sh\n" +
		"printf '%s ' \"$@\" >> " + logFile + "\n" +
		"printf '\\n' >> " + logFile + "\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New([]string{"project:home"}, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := DefaultHotkeys()
	h.Agent = "7"
	h.Blocked = "m" // 7 is the blocked-filter default; move it aside.
	if err := m.SetHotkeys(h); err != nil {
		t.Fatalf("SetHotkeys: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: '9', Text: "9"})
	m = *mv.(*Model)
	if !reflect.DeepEqual(m.filters, []string{"project:home"}) {
		t.Fatalf("9 unexpectedly changed filters: %#v", m.filters)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: '7', Text: "7"})
	m = *mv.(*Model)
	if !reflect.DeepEqual(m.filters, []string{"project:home", "+agent"}) {
		t.Fatalf("7 did not toggle agent filter: %#v", m.filters)
	}
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(data), "project:home +agent status:pending export") {
		t.Fatalf("toggle did not reload with +agent filter: %s", data)
	}
}

func TestAgentFilterHotkeyNamedKeysAreCanonicalized(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	logFile := filepath.Join(tmp, "log.txt")

	script := "#!/bin/sh\n" +
		"printf '%s ' \"$@\" >> " + logFile + "\n" +
		"printf '\\n' >> " + logFile + "\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := m.SetAgentFilterHotkey("Tab"); err != nil {
		t.Fatalf("SetAgentFilterHotkey: %v", err)
	}
	if got := m.agentFilterHotkeyLabel(); got != "tab" {
		t.Fatalf("canonical hotkey label: got %q want %q", got, "tab")
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyTab, Text: "tab"})
	m = *mv.(*Model)
	if !reflect.DeepEqual(m.filters, []string{"+agent"}) {
		t.Fatalf("tab did not toggle agent filter: %#v", m.filters)
	}
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if !strings.Contains(string(data), "+agent status:pending export") {
		t.Fatalf("toggle did not reload with +agent filter: %s", data)
	}
}

func TestAgentFilterHotkeyRejectsUppercaseNamedKeyCollision(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := m.SetAgentFilterHotkey("Enter"); err == nil {
		t.Fatalf("expected collision for named hotkey Enter")
	}
	if got := m.agentFilterHotkeyLabel(); got != "4" {
		t.Fatalf("colliding named hotkey changed label: got %q want %q", got, "4")
	}
}

func TestAgentFilterHotkeyRejectsShellPromptSharedKeys(t *testing.T) {
	for _, key := range []string{":", ";"} {
		t.Run(key, func(t *testing.T) {
			var m Model
			if err := m.SetAgentFilterHotkey(key); err == nil {
				t.Fatalf("expected collision for shell prompt hotkey %q", key)
			}
			if got := m.agentFilterHotkeyLabel(); got != "4" {
				t.Fatalf("colliding shell prompt hotkey changed label: got %q want %q", got, "4")
			}
		})
	}
}

func TestAgentFilterHotkeyCollisionIsRejected(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"d\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"fi\n"

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", tmp+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := m.SetAgentFilterHotkey("u"); err == nil {
		t.Fatalf("expected collision for hotkey u")
	}
	if got := m.agentFilterHotkeyLabel(); got != "4" {
		t.Fatalf("colliding hotkey changed label: got %q want %q", got, "4")
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u no longer entered ultra mode after rejected hotkey")
	}
	if len(m.filters) != 0 {
		t.Fatalf("u unexpectedly changed filters after rejected hotkey: %#v", m.filters)
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	if m.showUltra {
		t.Fatalf("u no longer exited ultra mode after rejected hotkey")
	}
}

func setupUltraTaskSet(t *testing.T, tmp string) string {
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"beta bravo\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":3,\"uuid\":\"3\",\"description\":\"charlie delta\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

func setupUltraSearchTaskSet(t *testing.T, tmp string) string {
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha\",\"project\":\"home\",\"tags\":[\"blue\"],\"status\":\"pending\",\"entry\":\"\",\"priority\":\"H\",\"urgency\":0,\"annotations\":[{\"entry\":\"\",\"description\":\"project note\"}]}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"beta bravo\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":3,\"uuid\":\"3\",\"description\":\"charlie delta\",\"tags\":[\"home\"],\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

func setupUltraReloadTaskSet(t *testing.T, tmp string) (string, string) {
	taskPath := filepath.Join(tmp, "task")
	phaseFile := filepath.Join(tmp, "phase")
	if err := os.WriteFile(phaseFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	script := fmt.Sprintf("#!/bin/sh\n"+
		"phase=$(cat %q)\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  if [ \"$phase\" = \"1\" ]; then\n"+
		"    echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"one\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"L\",\"urgency\":0}'\n"+
		"    echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"two\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"M\",\"urgency\":0}'\n"+
		"    echo '{\"id\":3,\"uuid\":\"3\",\"description\":\"three\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"H\",\"urgency\":0}'\n"+
		"  else\n"+
		"    echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"one\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"H\",\"urgency\":0}'\n"+
		"    echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"two\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"L\",\"urgency\":0}'\n"+
		"    echo '{\"id\":3,\"uuid\":\"3\",\"description\":\"three\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"M\",\"urgency\":0}'\n"+
		"  fi\n"+
		"  exit 0\n"+
		"fi\n", phaseFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return taskPath, phaseFile
}

func setupUltraSearchReloadTaskSet(t *testing.T, tmp string) (string, string) {
	taskPath := filepath.Join(tmp, "task")
	phaseFile := filepath.Join(tmp, "phase")
	if err := os.WriteFile(phaseFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	script := fmt.Sprintf("#!/bin/sh\n"+
		"phase=$(cat %q)\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  if [ \"$phase\" = \"1\" ]; then\n"+
		"    echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha current\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"H\",\"urgency\":2}'\n"+
		"    echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"beta current\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"L\",\"urgency\":1}'\n"+
		"  else\n"+
		"    echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"omega current\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"H\",\"urgency\":2}'\n"+
		"    echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"alpha moved\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"L\",\"urgency\":1}'\n"+
		"  fi\n"+
		"  exit 0\n"+
		"fi\n", phaseFile)

	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return taskPath, phaseFile
}

func setupBasicTask(t *testing.T, tmp string) string {
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"y\",\"description\":\"beta\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

func setupShellTask(t *testing.T, tmp string) (string, string) {
	t.Helper()
	taskPath := filepath.Join(tmp, "task")
	runFile := filepath.Join(tmp, "run.txt")
	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  echo '{\"id\":2,\"uuid\":\"y\",\"description\":\"beta\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"case \"$1\" in\n"+
		"  _commands) printf 'add\\nmodify\\nprojects\\n' ; exit 0 ;;\n"+
		"  _columns) printf 'project\\ndue\\nstatus\\npriority\\n' ; exit 0 ;;\n"+
		"  _projects) printf 'tasksamurai\\nwork\\n' ; exit 0 ;;\n"+
		"  _tags) printf 'urgent\\nagent\\n' ; exit 0 ;;\n"+
		"  _ids) printf '1\\n2\\n' ; exit 0 ;;\n"+
		"  _uuids) printf 'uuid-1\\nuuid-2\\n' ; exit 0 ;;\n"+
		"  _udas) printf 'custom\\n' ; exit 0 ;;\n"+
		"esac\n"+
		"printf '%%s\\n' \"$@\" > %q\n"+
		"if [ \"$1\" = \"projects\" ] || [ \"$2\" = \"projects\" ]; then\n"+
		"  printf 'home\\nwork\\n'\n"+
		"fi\n", runFile)
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath, runFile
}

func setupSharedSearchTaskSet(t *testing.T, tmp string) string {
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"shared alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"y\",\"description\":\"shared beta\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

func setupEnv(t *testing.T, taskPath string) {
	origPath := os.Getenv("PATH")
	_ = os.Setenv("PATH", filepath.Dir(taskPath)+":"+origPath)
	t.Cleanup(func() { _ = os.Setenv("PATH", origPath) })

	tmp := filepath.Dir(taskPath)
	_ = os.Setenv("TASKDATA", tmp)
	_ = os.Setenv("TASKRC", "/dev/null")
	t.Cleanup(func() {
		_ = os.Unsetenv("TASKDATA")
		_ = os.Unsetenv("TASKRC")
	})
}

func TestEscClosesHelp(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'H', Text: "H"})
	m = *mv.(*Model)
	if !m.showHelp {
		t.Fatalf("help not shown")
	}

	mp := &m
	mv, _ = mp.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = *mv.(*Model)
	if m.showHelp {
		t.Fatalf("esc did not close help")
	}
}

func TestHelpListsCompactViewToggle(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'H', Text: "H"})
	m = *mv.(*Model)
	if !m.showHelp {
		t.Fatalf("help not shown")
	}

	view := ansi.Strip(m.activeHelpContent())
	if !strings.Contains(view, "toggle compact view") {
		t.Fatalf("help content missing compact view binding: %q", view)
	}
}

func TestEscDoesNotQuitFromTable(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc in table mode unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showHelp || m.showTaskDetail || m.showUltra {
		t.Fatalf("esc changed mode unexpectedly: help=%v detail=%v ultra=%v", m.showHelp, m.showTaskDetail, m.showUltra)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatalf("q in table mode did not return a quit command")
	}
	m = *mv.(*Model)
	if m.showHelp || m.showTaskDetail || m.showUltra {
		t.Fatalf("q changed mode unexpectedly: help=%v detail=%v ultra=%v", m.showHelp, m.showTaskDetail, m.showUltra)
	}
}

func TestQuitCancelsTaskOperationContext(t *testing.T) {
	m := Model{}
	ctx, cancel := m.taskOperationContext()
	defer cancel()

	_, cmd := m.handleQuitKey()
	if cmd == nil {
		t.Fatal("quit returned nil command; want tea.Quit")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("task operation context error = %v, want context canceled", ctx.Err())
	}
}

func TestCanceledTaskOperationContextReachesToggleStart(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	startedFile := filepath.Join(tmp, "started")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"if [ \"$1\" = \"1\" ] && [ \"$2\" = \"start\" ]; then\n"+
		"  printf started > %q\n"+
		"  exit 0\n"+
		"fi\n", startedFile)
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.cancelTaskOperations()

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if !strings.Contains(m.statusMsg, context.Canceled.Error()) {
		t.Fatalf("status = %q, want context canceled error", m.statusMsg)
	}
	if _, err := os.Stat(startedFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("start command ran despite canceled model context; stat error = %v", err)
	}
}

func TestQuitCancelsRunningShellCommand(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	startedFile := filepath.Join(tmp, "started")
	finishedFile := filepath.Join(tmp, "finished")

	script := fmt.Sprintf("#!/bin/sh\n"+
		"if echo \"$@\" | grep -q export; then\n"+
		"  echo '{\"id\":1,\"uuid\":\"x\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n"+
		"  exit 0\n"+
		"fi\n"+
		"printf started > %q\n"+
		"sleep 10\n"+
		"printf finished > %q\n", startedFile, finishedFile)
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	for _, r := range "projects" {
		mv, _ = (&m).Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatalf("enter did not return shell command")
	}

	done := make(chan tea.Msg, 1)
	go func() {
		done <- cmd()
	}()

	if !waitForFile(startedFile, 2*time.Second) {
		m.cancelTaskOperations()
		t.Fatalf("shell command did not start")
	}

	// The first q waits for the running command; the second quits now.
	if _, wait := m.handleQuitKey(); wait != nil || !m.quitWhenDrained {
		t.Fatalf("first q should wait for the running command")
	}
	_, quitCmd := m.handleQuitKey()
	if quitCmd == nil {
		t.Fatalf("second quit returned nil command; want tea.Quit")
	}

	select {
	case msg := <-done:
		doneMsg, ok := msg.(shellDoneMsg)
		if !ok {
			t.Fatalf("shell command returned %T, want shellDoneMsg", msg)
		}
		if !errors.Is(doneMsg.err, context.Canceled) {
			t.Fatalf("shell command error = %v, want context canceled", doneMsg.err)
		}
	case <-time.After(2 * time.Second):
		m.cancelTaskOperations()
		t.Fatal("shell command did not stop after quit canceled task operations")
	}

	if _, err := os.Stat(finishedFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shell command reached finish marker after quit; stat error = %v", err)
	}
}

func waitForFile(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestEscDoesNotQuitUltraStartup(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.SetUltra(true)

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc in ultra startup unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("esc in ultra startup exited ultra mode")
	}

	m.ultraSearchRegex = regexp.MustCompile("alpha")
	m.ultraFiltered = []int{0}
	m.ultraSearchInput.SetValue("alpha")

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc in ultra startup with search unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("esc in ultra startup with search exited ultra mode")
	}
	if m.ultraSearchRegex != nil {
		t.Fatalf("esc in ultra startup with search did not clear ultraSearchRegex")
	}
	if m.ultraFiltered != nil {
		t.Fatalf("esc in ultra startup with search did not clear ultraFiltered")
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatalf("q in ultra startup did not return a quit command")
	}
}

func TestUltraHelpUsesUltraBindingsAndClosesBeforeLeavingUltra(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = *mv.(*Model)

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'H', Text: "H"})
	if cmd != nil {
		t.Fatalf("H unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showHelp {
		t.Fatalf("H did not open help in ultra mode")
	}
	if !m.showUltra {
		t.Fatalf("opening help unexpectedly exited ultra mode")
	}

	view := ansi.Strip(m.activeHelpContent())
	if !strings.Contains(view, "search ultra cards") {
		t.Fatalf("ultra help content missing ultra search binding: %q", view)
	}
	if !strings.Contains(view, "exit ultra mode") {
		t.Fatalf("ultra help content missing ultra exit binding: %q", view)
	}
	if !strings.Contains(view, "open URL, @file, or Jira issue in browser") {
		t.Fatalf("ultra help content missing open-url binding: %q", view)
	}
	if strings.Contains(view, "edit current field") {
		t.Fatalf("ultra help rendered normal-only inline edit binding: %q", view)
	}
	if !strings.Contains(view, "toggle compact view") {
		t.Fatalf("ultra help content missing compact view binding: %q", view)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc while ultra help is open unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showHelp {
		t.Fatalf("esc did not close ultra help")
	}
	if !m.showUltra {
		t.Fatalf("esc while ultra help is open unexpectedly exited ultra mode")
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("second esc in ultra mode unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showUltra {
		t.Fatalf("second esc did not exit ultra mode")
	}
}

func TestUltraHelpSearchUsesUltraHelpLines(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	step := func(msg tea.Msg) {
		t.Helper()
		mv, _ := (&m).Update(msg)
		m = *mv.(*Model)
	}

	step(tea.WindowSizeMsg{Width: 120, Height: 24})
	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	step(tea.KeyPressMsg{Code: 'H', Text: "H"})
	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "URL" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := len(m.helpSearchMatches); got == 0 {
		t.Fatalf("ultra help search for 'URL' should match, got 0 matches")
	}

	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "ultra" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := len(m.helpSearchMatches); got == 0 {
		t.Fatalf("ultra help search did not match ultra-specific help content")
	}
}

func TestUltraExitHotkeysClearUltraState(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	m.ultraFocusedID = 42
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("u did not clear ultraFocusedID, got %d", m.ultraFocusedID)
	}

	m.ultraSearchRegex = regexp.MustCompile("alpha")
	m.ultraFiltered = []int{0, 1}
	m.ultraSearchInput.SetValue("ultra needle")
	m.ultraFocusedID = 17

	// First q clears the active search but stays in ultra mode.
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd != nil {
		t.Fatalf("q with active search unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("q with active search should stay in ultra mode")
	}
	if m.ultraSearchRegex != nil {
		t.Fatalf("first q did not clear ultraSearchRegex")
	}
	if m.ultraFiltered != nil {
		t.Fatalf("first q did not clear ultraFiltered")
	}

	// Second q (no active search) exits ultra mode.
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd != nil {
		t.Fatalf("q in ultra mode (no search) unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showUltra {
		t.Fatalf("second q did not exit ultra mode")
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("q did not clear ultraFocusedID, got %d", m.ultraFocusedID)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command on re-entry")
	}
	m = *mv.(*Model)
	m.ultraFocusedID = 23
	m.ultraSearchRegex = regexp.MustCompile("beta")
	m.ultraFiltered = []int{2}
	m.ultraSearchInput.SetValue("second needle")

	// First esc clears the active search, stays in ultra.
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc with active search unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("esc with active search should stay in ultra mode")
	}
	if m.ultraSearchRegex != nil {
		t.Fatalf("first esc did not clear ultraSearchRegex")
	}
	if m.ultraFiltered != nil {
		t.Fatalf("first esc did not clear ultraFiltered")
	}

	// Second esc (no active search) exits ultra mode.
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil {
		t.Fatalf("esc in ultra mode (no search) unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showUltra {
		t.Fatalf("second esc did not exit ultra mode")
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("esc did not clear ultraFocusedID, got %d", m.ultraFocusedID)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not re-enter ultra mode")
	}
	m.ultraCursor = 2
	m.ultraFocusedID = 31

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u in ultra mode unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.showUltra {
		t.Fatalf("u did not exit ultra mode")
	}
	if got := m.tbl.Cursor(); got != 2 {
		t.Fatalf("u did not preserve table cursor: got %d want 2", got)
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("u did not clear ultraFocusedID, got %d", m.ultraFocusedID)
	}
}

func TestUltraSearchFiltersNavigatesAndHighlights(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraSearchTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var expected []int
	for i, tsk := range m.tasks {
		if tsk.Project == "home" || strings.Contains(strings.Join(tsk.Tags, " "), "home") {
			expected = append(expected, i)
		}
	}
	if len(expected) != 2 {
		t.Fatalf("test setup failed: expected 2 matching tasks, got %d", len(expected))
	}

	step := func(msg tea.KeyPressMsg) {
		t.Helper()
		mv, _ := (&m).Update(msg)
		m = *mv.(*Model)
	}

	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}

	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.ultraSearching {
		t.Fatalf("/ did not start ultra search")
	}
	for _, r := range "home" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.ultraSearching {
		t.Fatalf("enter did not close ultra search")
	}
	if m.ultraSearchRegex == nil {
		t.Fatalf("enter did not compile ultra search regex")
	}
	if !reflect.DeepEqual(m.ultraFiltered, expected) {
		t.Fatalf("unexpected ultraFiltered: got %#v want %#v", m.ultraFiltered, expected)
	}
	if m.ultraCursor != 0 || m.ultraOffset != 0 {
		t.Fatalf("search did not reset cursor/offset, got cursor=%d offset=%d", m.ultraCursor, m.ultraOffset)
	}
	if structured := m.ultraSearchText(m.tasks[0]); !regexp.MustCompile(`proj:`).MatchString(structured) {
		t.Fatalf("ultra search text lost card line structure: %q", structured)
	}

	filtered := m.ultraTaskList()
	if len(filtered) != 2 {
		t.Fatalf("unexpected filtered task count: %d", len(filtered))
	}
	plain := m.renderUltraCard(filtered[0], 80, true, nil)
	highlighted := m.renderUltraCard(filtered[0], 80, true, m.ultraSearchRegex)
	if plain == highlighted {
		t.Fatalf("search highlighting did not change rendered card")
	}
	if ansi.Strip(plain) != ansi.Strip(highlighted) {
		t.Fatalf("search highlighting changed visible text")
	}
	labelHighlighted := m.renderUltraCard(filtered[0], 80, true, regexp.MustCompile(`proj:`))
	if labelHighlighted == plain {
		t.Fatalf("label search did not change rendered card")
	}
	if ansi.Strip(labelHighlighted) != ansi.Strip(plain) {
		t.Fatalf("label search highlighting changed visible text")
	}
	combinedHighlighted := m.renderUltraCard(filtered[0], 80, true, regexp.MustCompile(`proj: home`))
	if combinedHighlighted == plain {
		t.Fatalf("combined meta search did not change rendered card")
	}
	if ansi.Strip(combinedHighlighted) != ansi.Strip(plain) {
		t.Fatalf("combined meta search highlighting changed visible text")
	}
	priorityHighlighted := m.renderUltraCard(filtered[0], 80, true, regexp.MustCompile(`H`))
	if priorityHighlighted == plain {
		t.Fatalf("priority search did not change rendered card")
	}
	if ansi.Strip(priorityHighlighted) != ansi.Strip(plain) {
		t.Fatalf("priority search highlighting changed visible text")
	}

	step(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if got := m.ultraTaskList()[m.ultraCursor].ID; got != filtered[1].ID {
		t.Fatalf("n did not move to next filtered task: got %d want %d", got, filtered[1].ID)
	}
	step(tea.KeyPressMsg{Code: 'N', Text: "N"})
	if got := m.ultraTaskList()[m.ultraCursor].ID; got != filtered[0].ID {
		t.Fatalf("N did not move to previous filtered task: got %d want %d", got, filtered[0].ID)
	}

	prevFiltered := append([]int(nil), m.ultraFiltered...)
	prevRegex := m.ultraSearchRegex
	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	step(tea.KeyPressMsg{Code: '[', Text: "["})
	if !m.ultraSearching {
		t.Fatalf("invalid regex should keep ultra search open")
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !reflect.DeepEqual(m.ultraFiltered, prevFiltered) {
		t.Fatalf("invalid regex changed filtered tasks: got %#v want %#v", m.ultraFiltered, prevFiltered)
	}
	if m.ultraSearchRegex != prevRegex {
		t.Fatalf("invalid regex changed active regex: got %#v want %#v", m.ultraSearchRegex, prevRegex)
	}
	step(tea.KeyPressMsg{Code: tea.KeyEsc})

	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "annotation" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := len(m.ultraTaskList()); got != 0 {
		t.Fatalf("search matched invisible annotation label, got %d tasks", got)
	}

	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "beta bravo" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := len(m.ultraTaskList()); got != 1 {
		t.Fatalf("multi-word ultra search match count = %d, want 1", got)
	}
	if got := m.ultraTaskList()[0].ID; got != 2 {
		t.Fatalf("multi-word ultra search matched task %d, want 2", got)
	}
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 24, Height: 24})
	m = *mv.(*Model)
	if got := len(m.ultraTaskList()); got != 1 {
		t.Fatalf("resize changed multi-word ultra search match count = %d, want 1", got)
	}
	if got := m.ultraTaskList()[0].ID; got != 2 {
		t.Fatalf("resize changed multi-word ultra search match to task %d, want 2", got)
	}

	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ultraSearchRegex != nil {
		t.Fatalf("empty ultra search did not clear regex")
	}
	if m.ultraFiltered != nil {
		t.Fatalf("empty ultra search did not clear filtered tasks")
	}
	if got := len(m.ultraTaskList()); got != len(m.tasks) {
		t.Fatalf("empty ultra search did not restore all tasks, got %d want %d", got, len(m.tasks))
	}
}

func TestUltraFocusedIDLifecycleAcrossNormalEditEntryAndReload(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if cmd != nil {
		t.Fatalf("resize unexpectedly returned a command")
	}
	m = *mv.(*Model)

	m.blinkEnabled = false
	m.editID = 1

	mv, cmd = (&m).Update(editDoneMsg{})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if m.ultraFocusedID != 0 {
		t.Fatalf("normal edit completion left ultraFocusedID=%d, want 0", m.ultraFocusedID)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if cmd != nil {
		t.Fatalf("j unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if got := m.tbl.Cursor(); got != 1 {
		t.Fatalf("cursor after j = %d, want 1", got)
	}

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("u left ultraFocusedID=%d, want 0", m.ultraFocusedID)
	}
	if got := m.ultraCursor; got != 1 {
		t.Fatalf("ultra cursor after entry = %d, want 1", got)
	}

	if err := m.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if m.ultraFocusedID != 0 {
		t.Fatalf("reload left ultraFocusedID=%d, want 0", m.ultraFocusedID)
	}
	if got := m.ultraCursor; got != 1 {
		t.Fatalf("ultra cursor after reload = %d, want 1", got)
	}
	if got := m.ultraTaskList()[m.ultraCursor].ID; got != 2 {
		t.Fatalf("reload snapped to task %d, want 2", got)
	}
	if got := m.tbl.Cursor(); got != 1 {
		t.Fatalf("table cursor after reload = %d, want 1", got)
	}
}

func TestUltraSearchReloadRebuildsMatches(t *testing.T) {
	tmp := t.TempDir()
	taskPath, phaseFile := setupUltraSearchReloadTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	step := func(msg tea.KeyPressMsg) {
		t.Helper()
		mv, _ := (&m).Update(msg)
		m = *mv.(*Model)
	}

	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "alpha" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})

	if got := len(m.ultraTaskList()); got != 1 {
		t.Fatalf("initial search match count = %d, want 1", got)
	}
	if got := m.ultraTaskList()[0].ID; got != 1 {
		t.Fatalf("initial search matched task %d, want 1", got)
	}

	if err := os.WriteFile(phaseFile, []byte("2"), 0o644); err != nil {
		t.Fatalf("WriteFile phase: %v", err)
	}
	if err := m.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}

	expectedRow := m.taskIndexByID(2)
	if expectedRow < 0 {
		t.Fatalf("reloaded tasks missing task 2")
	}
	if !reflect.DeepEqual(m.ultraFiltered, []int{expectedRow}) {
		t.Fatalf("reload did not rebuild search matches: got %#v want %#v", m.ultraFiltered, []int{expectedRow})
	}
	if got := len(m.ultraTaskList()); got != 1 {
		t.Fatalf("reloaded search match count = %d, want 1", got)
	}
	if got := m.ultraTaskList()[m.ultraCursor].ID; got != 2 {
		t.Fatalf("reload kept stale search match %d, want 2", got)
	}
	if got := m.tbl.Cursor(); got != expectedRow {
		t.Fatalf("table cursor after search reload = %d, want %d", got, expectedRow)
	}
}

func TestUltraEntryResizeAndNavigationBindings(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	step := func(msg tea.KeyPressMsg) {
		t.Helper()
		mv, cmd := (&m).Update(msg)
		if cmd != nil {
			t.Fatalf("%q unexpectedly returned a command", msg.String())
		}
		m = *mv.(*Model)
	}

	resize := func(width, height int) {
		t.Helper()
		mv, cmd := (&m).Update(tea.WindowSizeMsg{Width: width, Height: height})
		if cmd != nil {
			t.Fatalf("resize %dx%d unexpectedly returned a command", width, height)
		}
		m = *mv.(*Model)
	}

	resize(60, 16)

	step(tea.KeyPressMsg{Code: 'j', Text: "j"})
	step(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.tbl.Cursor() != 2 {
		t.Fatalf("table cursor = %d, want 2 before ultra entry", m.tbl.Cursor())
	}

	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}
	if m.ultraCursor != 2 {
		t.Fatalf("u: cursor = %d, want 2", m.ultraCursor)
	}
	// 2-line cards (status + description) all fit at offset 0 in a 60×16 window.
	if m.ultraOffset != 0 {
		t.Fatalf("u: offset = %d, want 0", m.ultraOffset)
	}
	if got := m.ultraVisibleCount(); got != 3 {
		t.Fatalf("u: visible count = %d, want 3", got)
	}
	if start := m.ultraVisibleStart(len(m.ultraTaskList())); m.ultraCursor < start || m.ultraCursor >= start+m.ultraVisibleCount() {
		t.Fatalf("u: cursor %d not visible at offset %d", m.ultraCursor, m.ultraOffset)
	}

	// At 60×7 budget=5: 2-line cards with 1-line separator → 2 cards fit (2+1+2=5).
	// cursor=2 → ultraEnsureVisible scrolls offset to 1 so cards 1 and 2 are shown.
	resize(60, 7)
	if m.ultraOffset != 1 {
		t.Fatalf("resize: offset = %d, want 1", m.ultraOffset)
	}
	if got := m.ultraVisibleCount(); got != 2 {
		t.Fatalf("resize: visible count = %d, want 2", got)
	}
	if start := m.ultraVisibleStart(len(m.ultraTaskList())); m.ultraCursor < start || m.ultraCursor >= start+m.ultraVisibleCount() {
		t.Fatalf("resize: cursor %d not visible at offset %d", m.ultraCursor, m.ultraOffset)
	}

	step(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if m.ultraCursor != 1 {
		t.Fatalf("k: cursor = %d, want 1", m.ultraCursor)
	}
	if m.ultraOffset != 1 {
		t.Fatalf("k: offset = %d, want 1", m.ultraOffset)
	}

	// pgdn += visibleCount(2): cursor 1→3 clamped to 2; still visible at offset 1.
	step(tea.KeyPressMsg{Code: tea.KeyPgDown, Text: "pgdn"})
	if m.ultraCursor != 2 {
		t.Fatalf("pgdn: cursor = %d, want 2", m.ultraCursor)
	}
	if m.ultraOffset != 1 {
		t.Fatalf("pgdn: offset = %d, want 1", m.ultraOffset)
	}

	// pgup -= visibleCount(2): cursor 2→0; ultraEnsureVisible scrolls offset to 0.
	step(tea.KeyPressMsg{Code: tea.KeyPgUp, Text: "pgup"})
	if m.ultraCursor != 0 {
		t.Fatalf("pgup: cursor = %d, want 0", m.ultraCursor)
	}
	if m.ultraOffset != 0 {
		t.Fatalf("pgup: offset = %d, want 0", m.ultraOffset)
	}

	step(tea.KeyPressMsg{Code: 'g', Text: "g"})
	if m.ultraCursor != 0 {
		t.Fatalf("g: cursor = %d, want 0", m.ultraCursor)
	}
	if m.ultraOffset != 0 {
		t.Fatalf("g: offset = %d, want 0", m.ultraOffset)
	}

	// G goes to last task (2); ultraEnsureVisible scrolls offset to 1.
	step(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if m.ultraCursor != 2 {
		t.Fatalf("G: cursor = %d, want 2", m.ultraCursor)
	}
	if m.ultraOffset != 1 {
		t.Fatalf("G: offset = %d, want 1", m.ultraOffset)
	}
}

func TestUltraEnsureVisibleOffsets(t *testing.T) {
	tasks := []task.Task{
		{ID: 1, UUID: "1", Description: "alpha", Status: "pending"},
		{ID: 2, UUID: "2", Description: "beta bravo", Status: "pending"},
		{ID: 3, UUID: "3", Description: "charlie delta", Status: "pending"},
	}

	tests := []struct {
		name       string
		tasks      []task.Task
		height     int
		cursor     int
		offset     int
		wantCursor int
		wantOffset int
	}{
		{
			name:       "empty list clamps cursor and offset",
			height:     7,
			cursor:     2,
			offset:     2,
			wantCursor: 0,
			wantOffset: 0,
		},
		{
			name:       "cursor above offset scrolls to cursor",
			tasks:      tasks,
			height:     7,
			cursor:     0,
			offset:     2,
			wantCursor: 0,
			wantOffset: 0,
		},
		{
			name:       "cursor below visible window scrolls down",
			tasks:      tasks,
			height:     7,
			cursor:     2,
			offset:     0,
			wantCursor: 2,
			wantOffset: 1,
		},
		{
			name: "cursor card taller than viewport scrolls directly to cursor",
			tasks: []task.Task{
				{ID: 1, UUID: "1", Description: "alpha", Status: "pending"},
				{ID: 2, UUID: "2", Description: strings.Repeat("long description ", 30), Status: "pending"},
				{ID: 3, UUID: "3", Description: "charlie", Status: "pending"},
			},
			height:     5,
			cursor:     1,
			offset:     0,
			wantCursor: 1,
			wantOffset: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := NewWithTaskwarrior(nil, "firefox", &fakeTaskwarrior{tasks: tt.tasks})
			if err != nil {
				t.Fatalf("NewWithTaskwarrior: %v", err)
			}
			m.tbl.SetWidth(60)
			m.windowHeight = tt.height
			m.ultraCursor = tt.cursor
			m.ultraOffset = tt.offset

			m.ultraEnsureVisible()

			if got := m.ultraCursor; got != tt.wantCursor {
				t.Fatalf("cursor = %d, want %d", got, tt.wantCursor)
			}
			if got := m.ultraOffset; got != tt.wantOffset {
				t.Fatalf("offset = %d, want %d", got, tt.wantOffset)
			}
		})
	}
}

func TestUltraVisibleCountMeasuredStopsAfterViewport(t *testing.T) {
	heights := []int{2, 2, 2, 2, 2}
	var measured []int

	got := ultraVisibleCountMeasured(len(heights), 0, 5, func(i int) int {
		measured = append(measured, i)
		return heights[i]
	})

	if got != 2 {
		t.Fatalf("visible count = %d, want 2", got)
	}
	wantMeasured := []int{0, 1, 2}
	if !reflect.DeepEqual(measured, wantMeasured) {
		t.Fatalf("measured indexes = %v, want %v", measured, wantMeasured)
	}
}

func TestUltraClipCardLines(t *testing.T) {
	// Lines are padded to the card width by the card style.
	padded := []string{
		strings.Repeat("x", 10),
		strings.Repeat("y", 10),
		strings.Repeat("z", 10),
	}

	if got := ultraClipCardLines(nil, 0, 10); got != nil {
		t.Fatalf("maxLines <= 0 should clip to nothing, got %v", got)
	}
	if got := ultraClipCardLines(padded, 0, 10); got != nil {
		t.Fatalf("maxLines <= 0 should clip to nothing, got %v", got)
	}
	if got := ultraClipCardLines(padded, 3, 10); !reflect.DeepEqual(got, padded) {
		t.Fatalf("card fitting within maxLines should pass through unchanged, got %v", got)
	}

	got := ultraClipCardLines(padded, 2, 10)
	want := []string{strings.Repeat("x", 10), strings.Repeat("y", 8) + "…"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("clipped lines = %q, want %q", got, want)
	}
	if len(got) != 2 {
		t.Fatalf("clipped line count = %d, want 2", len(got))
	}
	if !reflect.DeepEqual(padded, []string{strings.Repeat("x", 10), strings.Repeat("y", 10), strings.Repeat("z", 10)}) {
		t.Fatal("clipping must not mutate the input card lines")
	}
}

// TestUltraViewFillsGapWithClippedNextCard verifies that a card which does not
// fully fit in the remaining screen space still renders its first lines to
// fill the bottom of the ultra view instead of leaving a gap when task
// descriptions are huge.
func TestUltraViewFillsGapWithClippedNextCard(t *testing.T) {
	tasks := []task.Task{
		{ID: 1, UUID: "1", Description: "short task", Status: "pending"},
		{ID: 2, UUID: "2", Description: strings.Repeat("huge task text ", 200), Status: "pending"},
		{ID: 3, UUID: "3", Description: "tail task", Status: "pending"},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", &fakeTaskwarrior{tasks: tasks})
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	m.tbl.SetWidth(80)
	m.windowHeight = 24
	m.showUltra = true
	m.ultraCursor = 0
	m.ultraOffset = 0
	m.ultraEnsureVisible()

	lines := strings.Split(ansi.Strip(m.renderUltraModus()), "\n")
	if len(lines) != m.windowHeight {
		t.Fatalf("ultra view has %d lines, want %d to fill the window; got:\n%s",
			len(lines), m.windowHeight, strings.Join(lines, "\n"))
	}
	if !anyLineContains(lines, "short task") {
		t.Fatalf("first card missing from view; got:\n%s", strings.Join(lines, "\n"))
	}
	if !anyLineContains(lines, "huge task text") {
		t.Fatalf("clipped card lines missing from view; got:\n%s", strings.Join(lines, "\n"))
	}
	if anyLineContains(lines, "tail task") {
		t.Fatalf("third card rendered despite clipped second card; got:\n%s", strings.Join(lines, "\n"))
	}
	// The line above the bottom status bar is the clipped card's last visible
	// line and must signal that the card continues below the fold.
	lastCard := strings.TrimRight(lines[len(lines)-2], " ")
	if !strings.HasSuffix(lastCard, "…") {
		t.Fatalf("clipped card line does not end with continuation marker: %q", lastCard)
	}
}

// TestUltraViewClipsCardTallerThanViewport verifies that a card taller than
// the whole card budget (the card at the scroll offset) renders clipped from
// its first lines instead of blanking the screen.
func TestUltraViewClipsCardTallerThanViewport(t *testing.T) {
	tasks := []task.Task{
		{ID: 1, UUID: "1", Description: "small", Status: "pending"},
		{ID: 2, UUID: "2", Description: strings.Repeat("huge task text ", 200), Status: "pending"},
		{ID: 3, UUID: "3", Description: "charlie", Status: "pending"},
	}
	m, err := NewWithTaskwarrior(nil, "firefox", &fakeTaskwarrior{tasks: tasks})
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	m.tbl.SetWidth(80)
	m.windowHeight = 24
	m.showUltra = true
	m.ultraCursor = 1
	m.ultraOffset = 1
	m.ultraEnsureVisible()
	if m.ultraOffset != 1 {
		t.Fatalf("offset = %d, want 1 (cursor card taller than viewport)", m.ultraOffset)
	}

	lines := strings.Split(ansi.Strip(m.renderUltraModus()), "\n")
	if len(lines) != m.windowHeight {
		t.Fatalf("ultra view has %d lines, want %d to fill the window; got:\n%s",
			len(lines), m.windowHeight, strings.Join(lines, "\n"))
	}
	if !anyLineContains(lines, "huge task text") {
		t.Fatalf("clipped cursor card missing from view; got:\n%s", strings.Join(lines, "\n"))
	}
	lastCard := strings.TrimRight(lines[len(lines)-2], " ")
	if !strings.HasSuffix(lastCard, "…") {
		t.Fatalf("clipped card line does not end with continuation marker: %q", lastCard)
	}
}

func anyLineContains(lines []string, substr string) bool {
	for _, line := range lines {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

func TestUltraBlinkUsesVisibleSelectionAndRendersBlink(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	step := func(msg tea.KeyPressMsg) {
		t.Helper()
		mv, cmd := (&m).Update(msg)
		if cmd != nil {
			t.Fatalf("%q unexpectedly returned a command", msg.String())
		}
		m = *mv.(*Model)
	}

	mv, cmd := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if cmd != nil {
		t.Fatalf("resize unexpectedly returned a command")
	}
	m = *mv.(*Model)

	step(tea.KeyPressMsg{Code: 'j', Text: "j"})
	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}

	m.blinkID = m.tasks[m.ultraCursor].ID
	m.blinkOn = false
	baseView := m.renderUltraModus()
	m.blinkOn = true
	blinkView := m.renderUltraModus()
	if baseView == blinkView {
		t.Fatalf("ultra view did not change when blink state toggled")
	}

	beforeTable := m.tbl.Cursor()
	beforeUltra := m.ultraCursor
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if cmd != nil {
		t.Fatalf("blink navigation unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if m.tbl.Cursor() != beforeTable {
		t.Fatalf("blink navigation moved hidden table cursor: got %d want %d", m.tbl.Cursor(), beforeTable)
	}
	if m.ultraCursor != beforeUltra+1 {
		t.Fatalf("blink navigation did not move visible ultra cursor: got %d want %d", m.ultraCursor, beforeUltra+1)
	}
}

func TestUltraPriorityOpUsesUltraSelection(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	m.showUltra = true
	m.tbl.SetCursor(0)
	m.ultraCursor = 1

	hiddenID := m.tasks[m.tbl.Cursor()].ID
	selectedID := m.ultraTaskList()[m.ultraCursor].ID
	if hiddenID == selectedID {
		t.Fatalf("test setup failed: hidden and ultra selections match")
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if cmd != nil {
		t.Fatalf("ultra priority hotkey unexpectedly returned a command")
	}
	m = *mv.(*Model)

	if m.priorityID != selectedID {
		t.Fatalf("priority editor targeted task %d, want ultra-selected task %d", m.priorityID, selectedID)
	}
	if m.priorityID == hiddenID {
		t.Fatalf("priority editor followed hidden table cursor %d instead of ultra selection %d", hiddenID, selectedID)
	}
	if !m.prioritySelecting {
		t.Fatalf("priority editor was not activated")
	}
}

func TestSharedKeyRegistryDispatchesInNormalAndUltraModes(t *testing.T) {
	tests := []struct {
		name  string
		ultra bool
		key   tea.KeyPressMsg
		check func(t *testing.T, m Model)
	}{
		{
			name: "normal priority",
			key:  tea.KeyPressMsg{Code: 'p', Text: "p"},
			check: func(t *testing.T, m Model) {
				if !m.prioritySelecting {
					t.Fatalf("normal p did not activate priority selection")
				}
				if got, want := m.priorityID, 1; got != want {
					t.Fatalf("normal p targeted task %d, want %d", got, want)
				}
			},
		},
		{
			name:  "ultra priority",
			ultra: true,
			key:   tea.KeyPressMsg{Code: 'p', Text: "p"},
			check: func(t *testing.T, m Model) {
				if !m.prioritySelecting {
					t.Fatalf("ultra p did not activate priority selection")
				}
				if got, want := m.priorityID, 2; got != want {
					t.Fatalf("ultra p targeted task %d, want %d", got, want)
				}
			},
		},
		{
			name: "normal add",
			key:  tea.KeyPressMsg{Code: '+', Text: "+"},
			check: func(t *testing.T, m Model) {
				if !m.addingTask {
					t.Fatalf("normal + did not activate add input")
				}
			},
		},
		{
			name:  "ultra add",
			ultra: true,
			key:   tea.KeyPressMsg{Code: '+', Text: "+"},
			check: func(t *testing.T, m Model) {
				if !m.addingTask {
					t.Fatalf("ultra + did not activate add input")
				}
				if !m.showUltra {
					t.Fatalf("ultra + exited ultra mode")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			taskPath := setupUltraTaskSet(t, tmp)
			setupEnv(t, taskPath)

			m, err := New(nil, "firefox")
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if tt.ultra {
				m.showUltra = true
				m.tbl.SetCursor(0)
				m.ultraCursor = 1
			}

			mv, cmd := (&m).Update(tt.key)
			if cmd != nil {
				t.Fatalf("%s unexpectedly returned a command", tt.name)
			}
			tt.check(t, *mv.(*Model))
		})
	}
}

func TestEnterRemainsModeSpecificInNormalAndUltraModes(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	normal, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New normal: %v", err)
	}

	mv, cmd := (&normal).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		t.Fatalf("normal enter unexpectedly returned a command")
	}
	normal = *mv.(*Model)
	if !normal.showTaskDetail {
		t.Fatalf("normal enter did not open task detail")
	}
	if normal.editID != 0 {
		t.Fatalf("normal enter started edit for task %d", normal.editID)
	}

	ultra, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New ultra: %v", err)
	}
	ultra.showUltra = true
	ultra.tbl.SetCursor(0)
	ultra.ultraCursor = 1

	mv, cmd = (&ultra).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	ultra = *mv.(*Model)
	if cmd == nil {
		t.Fatalf("ultra enter did not return edit command")
	}
	if ultra.showTaskDetail {
		t.Fatalf("ultra enter opened task detail")
	}
	if got, want := ultra.editID, 2; got != want {
		t.Fatalf("ultra enter targeted task %d, want %d", got, want)
	}
}

func TestUltraOpenURLHotkeyUsesUltraSelection(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	openLog := filepath.Join(tmp, "open.log")
	browserPath := filepath.Join(tmp, "browser")

	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  echo '{\"id\":2,\"uuid\":\"2\",\"description\":\"beta https://example.com\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}

	browserScript := "#!/bin/sh\n" +
		"echo \"$1\" >> " + openLog + "\n"
	if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
		t.Fatal(err)
	}

	setupEnv(t, taskPath)

	m, err := New(nil, browserPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	m.showUltra = true
	m.tbl.SetCursor(0)
	m.ultraCursor = 1

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatalf("ultra open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)

	msg := cmd()
	done, ok := msg.(openURLDoneMsg)
	if !ok {
		t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
	}
	if done.err != nil {
		t.Fatalf("open URL command failed: %v", done.err)
	}
	mv, cmd = (&m).Update(done)
	if cmd == nil {
		t.Fatalf("successful open URL did not start blink")
	}
	m = *mv.(*Model)

	if !waitForFile(openLog, 2*time.Second) {
		t.Fatalf("browser log was not written")
	}
	data, err := os.ReadFile(openLog)
	if err != nil {
		t.Fatalf("read open log: %v", err)
	}
	if strings.TrimSpace(string(data)) != "https://example.com" {
		t.Fatalf("browser not called with ultra-selected url: %q", data)
	}

	// Clear the blink state so we can test the no-URL path with a second keypress.
	m.blinkID = 0
	m.blinkOn = false
	m.ultraCursor = 0

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd != nil {
		t.Fatalf("ultra open URL for task without url unexpectedly returned a command")
	}
	m = *mv.(*Model)

	data, err = os.ReadFile(openLog)
	if err != nil {
		t.Fatalf("read open log after no-url task: %v", err)
	}
	if strings.TrimSpace(string(data)) != "https://example.com" {
		t.Fatalf("browser was called for task without url: %q", data)
	}
}

func TestOpenURLStartErrorShowsStatus(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")

	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha https://example.com\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	m, err := New(nil, filepath.Join(tmp, "missing-browser"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatalf("open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)
	if m.statusMsg != "" {
		t.Fatalf("status was set before async command completed: %q", m.statusMsg)
	}

	msg := cmd()
	done, ok := msg.(openURLDoneMsg)
	if !ok {
		t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
	}
	if done.err == nil {
		t.Fatalf("open URL command unexpectedly succeeded")
	}

	mv, cmd = (&m).Update(done)
	if cmd != nil {
		t.Fatalf("failed open URL unexpectedly returned a follow-up command")
	}
	m = *mv.(*Model)
	if !strings.Contains(m.statusMsg, "Error: opening browser:") {
		t.Fatalf("status = %q, want browser start error", m.statusMsg)
	}
}

func TestOpenURLCommandDoesNotWaitForBrowserExit(t *testing.T) {
	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	browserPath := filepath.Join(tmp, "browser")

	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha https://example.com\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}

	browserScript := "#!/bin/sh\n" +
		"sleep 2\n"
	if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	m, err := New(nil, browserPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	start := time.Now()
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("Update blocked for %s", elapsed)
	}
	if cmd == nil {
		t.Fatalf("open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)

	done := make(chan tea.Msg, 1)
	start = time.Now()
	go func() {
		done <- cmd()
	}()

	select {
	case msg := <-done:
		if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
			t.Fatalf("open URL command waited for browser exit: %s", elapsed)
		}
		done, ok := msg.(openURLDoneMsg)
		if !ok {
			t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
		}
		if done.err != nil {
			t.Fatalf("open URL command failed: %v", done.err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("open URL command did not return promptly")
	}
}

func TestOpenURLCommandReapsBrowserProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires /proc process state")
	}

	tmp := t.TempDir()
	taskPath := filepath.Join(tmp, "task")
	pidPath := filepath.Join(tmp, "browser.pid")
	browserPath := filepath.Join(tmp, "browser")

	taskScript := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"alpha https://example.com\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(taskScript), 0o755); err != nil {
		t.Fatal(err)
	}

	browserScript := "#!/bin/sh\n" +
		"echo $$ > " + pidPath + "\n"
	if err := os.WriteFile(browserPath, []byte(browserScript), 0o755); err != nil {
		t.Fatal(err)
	}
	setupEnv(t, taskPath)

	m, err := New(nil, browserPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatalf("open URL unexpectedly returned no command")
	}
	m = *mv.(*Model)

	msg := cmd()
	done, ok := msg.(openURLDoneMsg)
	if !ok {
		t.Fatalf("open URL command returned %T, want openURLDoneMsg", msg)
	}
	if done.err != nil {
		t.Fatalf("open URL command failed: %v", done.err)
	}

	if !waitForFile(pidPath, 2*time.Second) {
		t.Fatalf("browser pid file was not written")
	}
	data, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatalf("read browser pid: %v", err)
	}
	procPath := filepath.Join("/proc", strings.TrimSpace(string(data)))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(procPath); errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("browser process still exists at %s; child may not have been reaped", procPath)
}

func TestUltraReloadPreservesFilteredSelection(t *testing.T) {
	tmp := t.TempDir()
	taskPath, phaseFile := setupUltraReloadTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if got := m.tasks; len(got) != 3 || got[0].ID != 3 || got[1].ID != 2 || got[2].ID != 1 {
		t.Fatalf("unexpected initial sort order: %+v", got)
	}

	m.showUltra = true
	m.ultraFiltered = []int{0, 2}
	m.ultraCursor = 1
	m.ultraOffset = 0
	if got := m.ultraTaskList(); len(got) != 2 || got[0].ID != 3 || got[1].ID != 1 {
		t.Fatalf("unexpected initial ultra filter list: %+v", got)
	}

	if err := os.WriteFile(phaseFile, []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}

	if got := m.tasks; len(got) != 3 || got[0].ID != 1 || got[1].ID != 3 || got[2].ID != 2 {
		t.Fatalf("unexpected reloaded sort order: %+v", got)
	}
	if !reflect.DeepEqual(m.ultraFiltered, []int{1, 0}) {
		t.Fatalf("ultraFiltered was not rebuilt from task IDs: %#v", m.ultraFiltered)
	}
	if got := m.ultraTaskList(); len(got) != 2 || got[0].ID != 3 || got[1].ID != 1 {
		t.Fatalf("ultra task list changed selection order: %+v", got)
	}
	if got := m.ultraTaskList()[m.ultraCursor].ID; got != 1 {
		t.Fatalf("ultra cursor drifted after reload: got task %d want 1", got)
	}
}

func TestUltraInlineOverlayRenders(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if cmd != nil {
		t.Fatalf("resize unexpectedly returned a command")
	}
	m = *mv.(*Model)

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if cmd != nil {
		t.Fatalf("u unexpectedly returned a command")
	}
	m = *mv.(*Model)

	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if cmd != nil {
		t.Fatalf("f unexpectedly returned a command")
	}
	m = *mv.(*Model)
	if !m.filterEditing {
		t.Fatalf("f did not activate filter editing in ultra mode")
	}

	view := m.View().Content
	if !strings.Contains(view, "filter:") {
		t.Fatalf("ultra view did not render filter overlay: %q", view)
	}
}

func TestShellPromptRendersInNormalAndUltraModes(t *testing.T) {
	tmp := t.TempDir()
	taskPath, _ := setupShellTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = *mv.(*Model)

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	if cmd == nil {
		t.Fatalf(": should start async completion loading")
	}
	mv, _ = (&m).Update(cmd())
	m = *mv.(*Model)
	if !m.shellActive {
		t.Fatalf(": did not activate shell prompt in normal mode")
	}
	if !strings.Contains(m.View().Content, "task ") {
		t.Fatalf("normal view did not render shell prompt")
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = *mv.(*Model)
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	mv, cmd = (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	if !m.shellActive {
		t.Fatalf(": did not activate shell prompt in ultra mode")
	}
	if !strings.Contains(m.View().Content, "task ") {
		t.Fatalf("ultra view did not render shell prompt")
	}
}

func TestShellPromptForSelectedTaskPrefillsUUID(t *testing.T) {
	tmp := t.TempDir()
	taskPath, _ := setupShellTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: ';', Text: ";"})
	m = *mv.(*Model)
	if !m.shellActive {
		t.Fatalf("; did not activate shell prompt in normal mode")
	}
	if got := m.shellInput.Value(); got != "x " {
		t.Fatalf("normal ; prefill = %q, want %q", got, "x ")
	}
	if cmd == nil {
		t.Fatalf("; should start async completion loading")
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = *mv.(*Model)
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = *mv.(*Model)
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: ';', Text: ";"})
	m = *mv.(*Model)
	if !m.shellActive {
		t.Fatalf("; did not activate shell prompt in ultra mode")
	}
	if got := m.shellInput.Value(); got != "y " {
		t.Fatalf("ultra ; prefill = %q, want %q", got, "y ")
	}
}

func TestShellPromptExecutesCommandAndShowsOutput(t *testing.T) {
	tmp := t.TempDir()
	taskPath, runFile := setupShellTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = *mv.(*Model)

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	for _, r := range "projects" {
		mv, _ = (&m).Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("enter did not return shell command")
	}
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)

	data, err := os.ReadFile(runFile)
	if err != nil {
		t.Fatalf("read run file: %v", err)
	}
	if strings.TrimSpace(string(data)) != "rc.recurrence.confirmation=no\nprojects" {
		t.Fatalf("task command args = %q", data)
	}
	if !m.shellOutputVisible {
		t.Fatalf("command output did not open shell output panel")
	}
	if view := m.View().Content; !strings.Contains(view, "home") || !strings.Contains(view, "work") {
		t.Fatalf("output panel did not render task output: %q", view)
	}

	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = *mv.(*Model)
	if m.shellOutputVisible {
		t.Fatalf("esc did not close shell output panel")
	}
}

func TestShellPromptTabCompletion(t *testing.T) {
	tmp := t.TempDir()
	taskPath, _ := setupShellTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	mv, cmd := (&m).Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = *mv.(*Model)
	if cmd != nil {
		mv, _ = (&m).Update(cmd())
		m = *mv.(*Model)
	}
	for _, r := range "ad" {
		mv, _ = (&m).Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = *mv.(*Model)
	if got := m.shellInput.Value(); got != "add" {
		t.Fatalf("command completion = %q, want add", got)
	}

	m.shellInput.SetValue("project:tas")
	m.shellInput.CursorEnd()
	mv, _ = (&m).handleShellMode(tea.KeyPressMsg{Code: tea.KeyTab})
	m = *mv.(*Model)
	if got := m.shellInput.Value(); got != "project:tasksamurai" {
		t.Fatalf("project completion = %q, want project:tasksamurai", got)
	}

	m.shellInput.SetValue("+urg")
	m.shellInput.CursorEnd()
	mv, _ = (&m).handleShellMode(tea.KeyPressMsg{Code: tea.KeyTab})
	m = *mv.(*Model)
	if got := m.shellInput.Value(); got != "+urgent" {
		t.Fatalf("tag completion = %q, want +urgent", got)
	}
}

// TestExpandedCellViewNoDoubleRender is a regression test for a bug where
// expandedCellView() was appended to the layout unconditionally AND again
// inside the cellExpanded guard, producing a duplicate line when expanded.
// It verifies that:
//   - when cellExpanded is false, expandedCellView content is absent from View()
//   - when cellExpanded is true, expandedCellView content appears exactly once
//   - the expanded content does not appear when expandedCellView returns ""
func TestExpandedCellViewNoDoubleRender(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Give the model a non-zero window size so View() renders real content.
	m.windowHeight = 24
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = *mv.(*Model)

	// Determine what expandedCellView() currently returns so we know what to
	// search for in the full View() output.
	expanded := m.expandedCellView()
	if expanded == "" {
		t.Skip("expandedCellView returned empty string; cannot test placement")
	}

	// With cellExpanded false (the default), the expanded content must be absent.
	m.cellExpanded = false
	viewCollapsed := m.View()
	if strings.Contains(viewCollapsed.Content, expanded) {
		t.Fatalf("cellExpanded=false: expandedCellView content unexpectedly present in View()")
	}

	// With cellExpanded true, the expanded content must appear exactly once.
	m.cellExpanded = true
	viewExpanded := m.View()
	count := strings.Count(viewExpanded.Content, expanded)
	if count != 1 {
		t.Fatalf("cellExpanded=true: expandedCellView content appears %d times in View(), want exactly 1", count)
	}
}

func TestSearchExitHotkeys(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupBasicTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// enter search mode
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = *mv.(*Model)
	for _, r := range "alpha" {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mp := &m
	mv, cmd := mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if m.searchRegex == nil {
		t.Fatalf("search regex not set")
	}

	// escape search results with ESC
	mp = &m
	mv, cmd = mp.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if m.searchRegex != nil {
		t.Fatalf("esc did not clear search")
	}

	// search again and exit with q
	mp = &m
	mv, _ = mp.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = *mv.(*Model)
	for _, r := range "beta" {
		mp := &m
		mv, _ = mp.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = *mv.(*Model)
	}
	mp = &m
	mv, cmd = mp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if m.searchRegex == nil {
		t.Fatalf("search regex not set for q")
	}

	mp = &m
	mv, cmd = mp.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = *mv.(*Model)
	drainCmds(t, &m, cmd)
	if m.searchRegex != nil {
		t.Fatalf("q did not clear search")
	}
}

func TestUltraResizeSyncRefreshesNormalSearchSelection(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupSharedSearchTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	step := func(msg tea.Msg) {
		t.Helper()
		mv, cmd := (&m).Update(msg)
		m = *mv.(*Model)
		drainCmds(t, &m, cmd)
	}

	step(tea.WindowSizeMsg{Width: 120, Height: 24})
	step(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "shared" {
		step(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	step(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.searchRegex == nil {
		t.Fatalf("normal search regex not set")
	}
	if got := m.tbl.Cursor(); got != 0 {
		t.Fatalf("initial search cursor = %d, want 0", got)
	}
	if got := m.tbl.ColumnCursor(); got != 7 {
		t.Fatalf("initial search column = %d, want 7", got)
	}

	step(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}
	step(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if got := m.ultraCursor; got != 1 {
		t.Fatalf("ultra cursor = %d, want 1", got)
	}

	step(tea.WindowSizeMsg{Width: 100, Height: 24})
	if got := m.tbl.Cursor(); got != 1 {
		t.Fatalf("hidden table cursor after ultra resize = %d, want 1", got)
	}

	rows := m.tbl.Rows()
	wantPrev := m.taskToRowSearch(m.tasks[0], m.searchRegex, m.tblStyles, -1)
	wantNew := m.taskToRowSearch(m.tasks[1], m.searchRegex, m.tblStyles, m.tbl.ColumnCursor())
	if !reflect.DeepEqual(rows[0], wantPrev) {
		t.Fatalf("previous row retained stale search selection after ultra resize")
	}
	if !reflect.DeepEqual(rows[1], wantNew) {
		t.Fatalf("new row did not receive refreshed search selection after ultra resize")
	}
}

// setupSingleTask creates a fake task binary that returns exactly one task.
func setupSingleTask(t *testing.T, tmp string) string {
	t.Helper()
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  echo '{\"id\":1,\"uuid\":\"1\",\"description\":\"only task\",\"status\":\"pending\",\"entry\":\"\",\"priority\":\"\",\"urgency\":0}'\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

// setupEmptyTasks creates a fake task binary that returns no tasks.
func setupEmptyTasks(t *testing.T, tmp string) string {
	t.Helper()
	taskPath := filepath.Join(tmp, "task")
	script := "#!/bin/sh\n" +
		"if echo \"$@\" | grep -q export; then\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(taskPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return taskPath
}

// TestUltraSingleTaskCursorStaysAtZero verifies that with one task the cursor
// never advances beyond index 0 when navigating down or jumping to the end.
func TestUltraSingleTaskCursorStaysAtZero(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupSingleTask(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Enter ultra mode.
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}
	if len(m.ultraTaskList()) != 1 {
		t.Fatalf("expected 1 task, got %d", len(m.ultraTaskList()))
	}

	// Moving down on a single-task list must keep cursor at 0.
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = *mv.(*Model)
	if got := m.ultraCursor; got != 0 {
		t.Fatalf("j on single task: cursor = %d, want 0", got)
	}

	// Jump to end — still must be 0.
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = *mv.(*Model)
	if got := m.ultraCursor; got != 0 {
		t.Fatalf("G on single task: cursor = %d, want 0", got)
	}

	// Verify ultraVisibleCursor agrees.
	if got := m.ultraVisibleCursor(m.ultraTaskList()); got != 0 {
		t.Fatalf("ultraVisibleCursor on single task = %d, want 0", got)
	}
}

// TestUltraNoTasksRender verifies that renderUltraModus does not panic and
// returns a non-empty string containing "No tasks" when the task list is empty.
func TestUltraNoTasksRender(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupEmptyTasks(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Give the model a window size so rendering has a budget.
	mv, _ := (&m).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = *mv.(*Model)

	// Enter ultra mode.
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)

	// Force ultra mode on in case no tasks means it doesn't activate normally.
	m.showUltra = true

	if len(m.ultraTaskList()) != 0 {
		t.Fatalf("expected 0 tasks, got %d", len(m.ultraTaskList()))
	}

	rendered := m.renderUltraModus()
	if rendered == "" {
		t.Fatal("renderUltraModus returned empty string for empty task list")
	}
	stripped := ansi.Strip(rendered)
	if !strings.Contains(stripped, "No tasks") {
		t.Fatalf("renderUltraModus did not contain 'No tasks', got:\n%s", stripped)
	}
}

// TestUltraCursorClampAfterFilterZeroResults verifies that when a search filter
// leaves zero results the cursor is clamped to 0 and remains in-bounds.
func TestUltraCursorClampAfterFilterZeroResults(t *testing.T) {
	tmp := t.TempDir()
	taskPath := setupUltraTaskSet(t, tmp)
	setupEnv(t, taskPath)

	m, err := New(nil, "firefox")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Enter ultra mode.
	mv, _ := (&m).Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m = *mv.(*Model)
	if !m.showUltra {
		t.Fatalf("u did not enter ultra mode")
	}

	// Move cursor to the last task.
	mv, _ = (&m).Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = *mv.(*Model)
	if got := m.ultraCursor; got != 2 {
		t.Fatalf("G: cursor = %d, want 2", got)
	}

	// Apply a search that matches nothing — filter produces zero results.
	m.ultraSearchRegex = regexp.MustCompile("zzznomatch")
	m.ultraFiltered = m.ultraFilteredIndexes(m.ultraSearchRegex)
	if len(m.ultraFiltered) != 0 {
		t.Fatalf("expected zero filtered results, got %d", len(m.ultraFiltered))
	}

	// ultraEnsureVisible must clamp cursor to 0 for an empty list.
	m.ultraEnsureVisible()
	if got := m.ultraCursor; got != 0 {
		t.Fatalf("cursor after zero-result filter = %d, want 0", got)
	}
	if got := m.ultraOffset; got != 0 {
		t.Fatalf("offset after zero-result filter = %d, want 0", got)
	}

	// ultraVisibleCursor must return -1 for an empty task list.
	if got := m.ultraVisibleCursor(m.ultraTaskList()); got != -1 {
		t.Fatalf("ultraVisibleCursor for empty list = %d, want -1", got)
	}
}
