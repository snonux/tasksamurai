package ui

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

// handleEditDone handles completion of external editor
func (m *Model) handleEditDone(msg editDoneMsg) (tea.Model, tea.Cmd) {
	if m.taskFlight == taskFlightEditing {
		// Release the writer gate the editor held (scheduleTaskEdit).
		if m.statusMsg == m.taskFlightLabel {
			m.statusMsg = ""
		}
		m.endTaskFlight()
		m.finishTaskJob(nil)
	}
	if msg.err != nil {
		m.showError(fmt.Errorf("editor: %w", msg.err))
	}
	if m.showUltra {
		m.ultraFocusedID = m.editID
	}
	editID := m.editID
	m.editID = 0
	return m, m.scheduleTaskReload(reloadMeta{
		reason: reloadReasonEdit,
		editID: editID,
	})
}

// handleDescEditDone handles the completion of description editing
func (m *Model) handleDescEditDone(msg descEditDoneMsg) (tea.Model, tea.Cmd) {
	m.detailDescEditing = false
	if msg.tempFile != "" {
		defer func() { _ = os.Remove(msg.tempFile) }()
	}

	if msg.err != nil {
		return m, m.showStatusTimed(fmt.Sprintf("Edit error: %v", msg.err))
	}

	// Read the edited content
	content, err := os.ReadFile(msg.tempFile)
	if err != nil {
		return m, m.showStatusTimed(fmt.Sprintf("Error reading file: %v", err))
	}

	// Update the description
	newDesc := strings.TrimSpace(string(content))
	t := m.currentDetailTask()
	if t != nil {
		addr := taskAddress(*t)
		if m.blockJiraAddress(addr, "e") {
			return m, nil
		}
		if isJiraTask(t) {
			if err := validateDescription(newDesc); err != nil {
				return m, m.showErrorTimed(err)
			}
			return m, m.jiraFieldCommand(addr, "summary", newDesc)
		}
		// Save as a queued mutation job; the description is shown and the
		// detail field blinks at once.
		return m, m.scheduleMutateReload("Saving description…",
			mutateMeta{
				detailBlink: true, detailField: m.detailDescriptionFieldIndex(),
				addr: addr, patch: func(t *task.Task) { t.Description = newDesc },
			},
			func(ctx context.Context, tw task.Taskwarrior) error {
				return tw.SetDescriptionContext(ctx, addr, newDesc)
			})
	}

	return m, nil
}
