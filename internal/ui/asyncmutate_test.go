package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

// annotateRecordingTaskwarrior records annotation mutations so the async
// mutate+reload pipeline can be asserted end to end.
type annotateRecordingTaskwarrior struct {
	fakeTaskwarrior
	annotations []string
	annotateErr error
}

func (f *annotateRecordingTaskwarrior) AnnotateContext(_ context.Context, addr string, value string) error {
	f.annotations = append(f.annotations, addr+" "+value)
	return f.annotateErr
}

// startAnnotate opens the annotation input for task "one" with value typed.
func startAnnotate(m *Model, value string) {
	m.clearEditingModes()
	m.annotateID = 1
	m.annotateAddr = "one"
	m.annotating = true
	m.annotateInput.SetValue(value)
	m.annotateInput.Focus()
}

func TestAnnotateCommitShowsChangeAtOnceThenWrites(t *testing.T) {
	fake := &annotateRecordingTaskwarrior{fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()}}
	m := newBlinkTestModel(t, fake)
	startAnnotate(&m, "hello")

	mv, cmd := (&m).handleAnnotationMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	if cmd == nil {
		t.Fatalf("annotate commit returned no command")
	}
	if m.annotating {
		t.Fatalf("annotate commit did not exit edit mode")
	}
	if m.taskFlight != taskFlightMutating {
		t.Fatalf("taskFlight = %v, want mutating", m.taskFlight)
	}
	if len(fake.annotations) != 0 {
		t.Fatalf("mutation ran inside Update: %v", fake.annotations)
	}
	// The row shows the annotation, marked as not yet written, and blinks,
	// all before task(1) has been called.
	one := m.taskByUUID("one")
	if len(one.Annotations) != 1 || one.Annotations[0].Description != "hello" {
		t.Fatalf("annotations before write = %#v, want optimistic hello", one.Annotations)
	}
	if !m.isPendingWrite(*one) {
		t.Fatalf("row not marked pending before the write finished")
	}
	if m.blinkID != 1 {
		t.Fatalf("blinkID = %d at commit, want 1", m.blinkID)
	}

	mv, next := (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)

	if len(fake.annotations) != 1 || fake.annotations[0] != "one hello" {
		t.Fatalf("annotations = %v, want [one hello]", fake.annotations)
	}
	if m.isPendingWrite(*m.taskByUUID("one")) {
		t.Fatalf("row still marked pending after the write finished")
	}
	// The confirming export starts by itself once the writer is done.
	if m.taskFlight != taskFlightReloading {
		t.Fatalf("taskFlight = %v after DoneMsg, want the confirming reload", m.taskFlight)
	}
	exportsBefore := len(fake.exportFilters)
	mv, _ = (&m).Update(cmdMsg[taskReloadDoneMsg](t, next))
	m = *mv.(*Model)
	if m.taskFlight != taskFlightIdle || len(fake.exportFilters) != exportsBefore+1 {
		t.Fatalf("flight = %v exports = %d, want idle after one export", m.taskFlight, len(fake.exportFilters)-exportsBefore)
	}
}

func TestMutateFailureReopensEditModeWithTypedValue(t *testing.T) {
	fake := &annotateRecordingTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()},
		annotateErr:     errors.New("rejected"),
	}
	m := newBlinkTestModel(t, fake)
	startAnnotate(&m, "hello")

	mv, cmd := (&m).handleAnnotationMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	mv, next := (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)

	// The mutation failed, so the annotation mode is re-opened with the
	// typed value intact instead of silently dropping it.
	if !m.annotating {
		t.Fatalf("annotation mode not restored after mutate failure")
	}
	if got := m.annotateInput.Value(); got != "hello" {
		t.Fatalf("input value = %q after failed commit, want hello", got)
	}
	if !strings.Contains(m.statusMsg, "rejected") {
		t.Fatalf("statusMsg = %q, want mutation error", m.statusMsg)
	}
	// The optimistic annotation is taken back by the reload the failure
	// requested.
	mv, _ = (&m).Update(cmdMsg[taskReloadDoneMsg](t, next))
	m = *mv.(*Model)
	if got := m.taskByUUID("one").Annotations; len(got) != 0 {
		t.Fatalf("annotations after failed write = %#v, want none", got)
	}
}

func TestMutateFailureKeepsNewerInputOpen(t *testing.T) {
	fake := &annotateRecordingTaskwarrior{
		fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()},
		annotateErr:     errors.New("rejected"),
	}
	m := newBlinkTestModel(t, fake)
	startAnnotate(&m, "hello")
	mv, cmd := (&m).handleAnnotationMode(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = *mv.(*Model)

	// The user has already moved on to typing a new task.
	m.addingTask = true
	m.addInput.SetValue("next thing")

	mv, _ = (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)
	if m.annotating || !m.addingTask || m.addInput.Value() != "next thing" {
		t.Fatalf("failed write replaced the input the user is typing in")
	}
	if !strings.Contains(m.statusMsg, "rejected") {
		t.Fatalf("statusMsg = %q, want mutation error", m.statusMsg)
	}
}

func TestMutateDoneIgnoresStaleMessages(t *testing.T) {
	fake := &annotateRecordingTaskwarrior{fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()}}
	m := newBlinkTestModel(t, fake)
	m.beginTaskFlight(taskFlightMutating, "Annotating…")

	for _, gen := range []int{m.taskOpGen + 7, 0} {
		mv, cmd := (&m).handleMutateDone(mutateDoneMsg{gen: gen})
		m = *mv.(*Model)
		if cmd != nil || m.taskFlight != taskFlightMutating || m.reloadWanted {
			t.Fatalf("stale DoneMsg (gen %d) was applied", gen)
		}
	}
}

func TestMutateDonePushesUndoOnlyOnSuccess(t *testing.T) {
	fake := &annotateRecordingTaskwarrior{fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()}}
	m := newBlinkTestModel(t, fake)
	undo := &undoAction{label: "done", restores: []undoRestore{{uuid: "one", status: "pending"}}}

	// A mutate failure must leave the undo stack untouched and keep the
	// flight cleared.
	m.beginTaskFlight(taskFlightMutating, "Marking done…")
	mv, _ := (&m).handleMutateDone(mutateDoneMsg{gen: m.taskOpGen, err: errors.New("done failed"), meta: mutateMeta{undo: undo}})
	m = *mv.(*Model)
	if len(m.undoStack) != 0 {
		t.Fatalf("undo pushed after mutate failure: %#v", m.undoStack)
	}
	if m.taskFlight != taskFlightIdle {
		t.Fatalf("flight not cleared after mutate failure")
	}

	m.beginTaskFlight(taskFlightMutating, "Marking done…")
	mv, _ = (&m).handleMutateDone(mutateDoneMsg{gen: m.taskOpGen, meta: mutateMeta{undo: undo}})
	m = *mv.(*Model)
	if len(m.undoStack) != 1 || m.undoStack[0].label != "done" {
		t.Fatalf("undo stack = %#v, want one done entry", m.undoStack)
	}
}

// d submits the done job the moment it is pressed; the blink is only the
// visual confirmation, and the row leaves the list when it ends.
func TestDoneIsSubmittedWhenBlinkStarts(t *testing.T) {
	fake := &doneRecordingTaskwarrior{fakeTaskwarrior: fakeTaskwarrior{tasks: blinkTasks()}}
	m := newBlinkTestModel(t, fake)

	cmd := m.startBlink(1, true)
	if cmd == nil {
		t.Fatalf("startBlink returned no command")
	}
	if m.taskFlight != taskFlightMutating {
		t.Fatalf("flight = %v at blink start, want the done job running", m.taskFlight)
	}
	if len(fake.doneAddrs) != 0 {
		t.Fatalf("done ran inside Update: %v", fake.doneAddrs)
	}
	for i := 0; i < blinkCycles; i++ {
		mv, _ := (&m).Update(blinkMsg{gen: m.blinkGen})
		m = *mv.(*Model)
	}
	if m.blinkID != 0 {
		t.Fatalf("blinkID not cleared on final blink tick")
	}
	if m.taskByUUID("one") != nil {
		t.Fatalf("done row still listed after its blink ended")
	}

	mv, _ := (&m).Update(cmdMsg[mutateDoneMsg](t, cmd))
	m = *mv.(*Model)
	if len(fake.doneAddrs) != 1 || fake.doneAddrs[0] != "one" {
		t.Fatalf("done addresses = %v, want [one]", fake.doneAddrs)
	}
	if len(m.undoStack) != 1 || m.undoStack[0].label != "done" {
		t.Fatalf("undo stack = %#v, want one done entry pushed on success", m.undoStack)
	}
}

var _ task.Taskwarrior = (*annotateRecordingTaskwarrior)(nil)
