package ui

import (
	"strings"
	"testing"

	"github.com/xo/terminfo"

	"git.buetow.org/tasksamurai/internal/task"
)

func blockedDepsTestModel(t *testing.T, tasks []task.Task) (*Model, *fakeTaskwarrior) {
	t.Helper()
	fake := &fakeTaskwarrior{tasks: tasks}
	m, err := NewWithTaskwarrior(nil, "firefox", fake)
	if err != nil {
		t.Fatalf("NewWithTaskwarrior: %v", err)
	}
	return &m, fake
}

func findTaskByUUID(m *Model, uuid string) *task.Task {
	for i := range m.tasks {
		if m.tasks[i].UUID == uuid {
			return &m.tasks[i]
		}
	}
	return nil
}

func rowContainsItalic(m *Model, uuid string) bool {
	t := findTaskByUUID(m, uuid)
	if t == nil {
		return false
	}
	joined := strings.Join(m.taskToRowSearch(*t, nil, m.tblStyles, -1), " ")
	return strings.Contains(joined, "\x1b[3m")
}

// TestBlockedTaskRendersItalicWhenSupported checks the overview indicator for
// tasks blocked behind an unfinished dependency: the row renders in italics
// (cursive) so it reads at a glance as "waiting on other work", while the
// blocking task and independent tasks stay upright.
func TestBlockedTaskRendersItalicWhenSupported(t *testing.T) {
	m, _ := blockedDepsTestModel(t, []task.Task{
		{ID: 1, UUID: "u1", Description: "blocker", Status: "pending"},
		{ID: 2, UUID: "u2", Description: "independent", Status: "pending"},
		{ID: 3, UUID: "u3", Description: "blocked", Status: "pending", Depends: []string{"u1"}},
	})
	m.italicSupported = true

	if !rowContainsItalic(m, "u3") {
		t.Errorf("blocked task u3 missing italic row: %v", m.taskToRowSearch(*findTaskByUUID(m, "u3"), nil, m.tblStyles, -1))
	}
	if rowContainsItalic(m, "u1") {
		t.Errorf("blocking task u1 must not be italic")
	}
	if rowContainsItalic(m, "u2") {
		t.Errorf("independent task u2 must not be italic")
	}
}

// TestBlockedTaskPlainWhenItalicUnsupported checks the terminal-capability
// gate: without an advertised italic mode the blocked row stays plain instead
// of leaking a raw escape sequence.
func TestBlockedTaskPlainWhenItalicUnsupported(t *testing.T) {
	m, _ := blockedDepsTestModel(t, []task.Task{
		{ID: 1, UUID: "u1", Description: "blocker", Status: "pending"},
		{ID: 2, UUID: "u2", Description: "blocked", Status: "pending", Depends: []string{"u1"}},
	})
	m.italicSupported = false

	if rowContainsItalic(m, "u2") {
		t.Errorf("blocked task u2 must stay plain without italic support")
	}
}

// TestBlockedItalicClearsWhenDependencyCompletes checks that finishing the
// dependency unblocks the dependent task: after a reload the row is upright
// again. Completed or deleted dependencies never block.
func TestBlockedItalicClearsWhenDependencyCompletes(t *testing.T) {
	m, fake := blockedDepsTestModel(t, []task.Task{
		{ID: 1, UUID: "u1", Description: "blocker", Status: "pending"},
		{ID: 2, UUID: "u2", Description: "blocked", Status: "pending", Depends: []string{"u1"}},
	})
	m.italicSupported = true
	if !rowContainsItalic(m, "u2") {
		t.Fatal("setup: blocked task u2 should start italic")
	}

	for _, status := range []string{"completed", "deleted"} {
		fake.tasks[0].Status = status
		if err := m.reload(); err != nil {
			t.Fatalf("reload (%s): %v", status, err)
		}
		if rowContainsItalic(m, "u2") {
			t.Errorf("task u2 stays italic with dependency %s", status)
		}
	}
}

// TestIsBlockedTask checks the dependency-resolution rules on their own: only
// dependencies present in the loaded list and not done yet block a task, and
// done tasks are never blocked.
func TestIsBlockedTask(t *testing.T) {
	m := Model{incompleteUUIDs: map[string]bool{"u1": true, "u2": true}}
	cases := map[string]struct {
		depends []string
		status  string
		want    bool
	}{
		"pending dep blocks":     {[]string{"u1"}, "pending", true},
		"one of several blocks":  {[]string{"u3", "u2"}, "pending", true},
		"missing dep unblocked":  {[]string{"u-missing"}, "pending", false},
		"no deps":                {nil, "pending", false},
		"completed never blocks": {[]string{"u1"}, "completed", false},
	}
	for name, tc := range cases {
		if got := m.isBlockedTask(task.Task{Depends: tc.depends, Status: tc.status}); got != tc.want {
			t.Errorf("%s: isBlockedTask = %v, want %v", name, got, tc.want)
		}
	}
}

// TestIncompleteDependencyUUIDs checks which statuses keep a dependency
// blocking: everything not done (pending, waiting, recurring) blocks,
// completed and deleted do not, and the empty case returns a nil map that
// reads as unblocked.
func TestIncompleteDependencyUUIDs(t *testing.T) {
	tasks := []task.Task{
		{UUID: "u1", Status: "pending"},
		{UUID: "u2", Status: "waiting"},
		{UUID: "u3", Status: "recurring"},
		{UUID: "u4", Status: "completed"},
		{UUID: "u5", Status: "deleted"},
	}
	got := incompleteDependencyUUIDs(tasks)
	for _, uuid := range []string{"u1", "u2", "u3"} {
		if !got[uuid] {
			t.Errorf("incompleteUUIDs[%s] = false, want true", uuid)
		}
	}
	for _, uuid := range []string{"u4", "u5"} {
		if got[uuid] {
			t.Errorf("incompleteUUIDs[%s] = true, want false", uuid)
		}
	}
	if got := incompleteDependencyUUIDs(nil); got != nil {
		t.Errorf("incompleteDependencyUUIDs(nil) = %v, want nil", got)
	}
}

// TestDetectItalicSupport checks the terminfo gate: TERM values without an
// enter-italics capability (sitm) never turn on the blocked-row italics.
// The terminfo subtests skip when the system terminfo database is absent.
func TestDetectItalicSupport(t *testing.T) {
	for _, term := range []string{"", "dumb", "definitely-not-a-term"} {
		t.Setenv("TERM", term)
		if detectItalicSupport() {
			t.Errorf("TERM=%q: detectItalicSupport = true, want false", term)
		}
	}
	for _, term := range []string{"xterm-256color", "tmux-256color", "linux", "screen-256color"} {
		t.Run(term, func(t *testing.T) {
			ti, err := terminfo.Load(term)
			if err != nil {
				t.Skipf("terminfo entry for %s unavailable: %v", term, err)
			}
			t.Setenv("TERM", term)
			want := len(ti.Strings[terminfo.EnterItalicsMode]) > 0
			if got := detectItalicSupport(); got != want {
				t.Errorf("TERM=%q: detectItalicSupport = %v, want %v", term, got, want)
			}
		})
	}
}
