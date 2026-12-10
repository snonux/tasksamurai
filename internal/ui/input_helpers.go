package ui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

// handleEditingModes checks if we're in any editing mode and handles it
func (m *Model) handleEditingModes(msg tea.KeyPressMsg) (handled bool, model tea.Model, cmd tea.Cmd) {
	switch {
	case m.annotating:
		model, cmd = m.handleAnnotationMode(msg)
		return true, model, cmd
	case m.descEditing:
		model, cmd = m.handleDescriptionMode(msg)
		return true, model, cmd
	case m.tagsEditing:
		model, cmd = m.handleTagsMode(msg)
		return true, model, cmd
	case m.dueEditing:
		model, cmd = m.handleDueEditMode(msg)
		return true, model, cmd
	case m.recurEditing:
		model, cmd = m.handleRecurrenceMode(msg)
		return true, model, cmd
	case m.projEditing:
		model, cmd = m.handleProjectMode(msg)
		return true, model, cmd
	case m.prioritySelecting:
		model, cmd = m.handlePriorityMode(msg)
		return true, model, cmd
	case m.filterEditing:
		model, cmd = m.handleFilterMode(msg)
		return true, model, cmd
	case m.addingTask:
		model, cmd = m.handleAddTaskMode(msg)
		return true, model, cmd
	case m.searching:
		model, cmd = m.handleSearchMode(msg)
		return true, model, cmd
	case m.shellActive:
		model, cmd = m.handleShellMode(msg)
		return true, model, cmd
	case m.helpSearching:
		model, cmd = m.handleHelpSearchMode(msg)
		return true, model, cmd
	}
	return false, m, nil
}

// getSelectedTaskID extracts the task ID for the row under the cursor. It
// resolves the ID from the in-memory task list rather than reading a table
// cell, so it works in any view (including the compact view, which omits the
// dedicated ID column).
func (m *Model) getSelectedTaskID() (int, error) {
	t := m.getTaskAtCursor()
	if t == nil {
		return 0, fmt.Errorf("no row selected")
	}
	return t.ID, nil
}

// getSelectedTask extracts the task for the row under the cursor, mirroring
// getSelectedTaskID but returning the whole Task so callers can also derive
// the CLI address (taskAddress) for mutations.
func (m *Model) getSelectedTask() (*task.Task, error) {
	t := m.getTaskAtCursor()
	if t == nil {
		return nil, fmt.Errorf("no row selected")
	}
	return t, nil
}

// getTaskAtCursor returns the task at the current cursor position
func (m *Model) getTaskAtCursor() *task.Task {
	cursor := m.tbl.Cursor()
	if cursor < 0 || cursor >= len(m.tasks) {
		return nil
	}
	return &m.tasks[cursor]
}

// getTaskForOpenURL returns the task that should be used by the open-URL
// hotkey, honoring the active view's highlighted task.
func (m *Model) getTaskForOpenURL() *task.Task {
	if m.showTaskDetail {
		return m.currentDetailTask()
	}

	if m.showUltra {
		tasks := m.ultraTaskList()
		if m.ultraCursor < 0 || m.ultraCursor >= len(tasks) {
			return nil
		}
		return &tasks[m.ultraCursor]
	}

	return m.getTaskAtCursor()
}
