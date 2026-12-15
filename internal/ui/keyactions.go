package ui

import (
	"context"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"git.buetow.org/tasksamurai/internal/task"
)

func (m *Model) handleEditTask() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		return m.activateDescriptionEdit(t.ID, t.UUID, t)
	}
	if m.blockJiraAction("e") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	return m, m.scheduleTaskEdit(tsk.ID, taskAddress(*tsk))
}

// scheduleTaskEdit opens `task edit` for addr as a writer job. The editor is
// a task(1) writer too, so while a mutation is still running it waits its
// turn in the queue (normally a fraction of a second) instead of racing it.
func (m *Model) scheduleTaskEdit(id int, addr string) tea.Cmd {
	if strings.HasPrefix(addr, "jira:") {
		m.statusMsg = "Jira summaries use the inline editor"
		return nil
	}
	cmd, _ := m.submitTaskJob(taskJob{
		label: "Editing…",
		uuid:  m.uuidForAddress(addr),
		kind:  taskFlightEditing,
		start: func(mm *Model, _ int) tea.Cmd {
			// editID is resolved when the editor actually opens: jobs ahead
			// of it may have renumbered the pending IDs.
			mm.editID = id
			if t := mm.taskByUUID(addr); t != nil {
				mm.editID = t.ID
			}
			return mm.editCmd(addr)
		},
	})
	return cmd
}

func (m *Model) handleToggleStart() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		return m, m.scheduleJiraTransition(t, "toggle")
	}
	if m.blockJiraAction("s") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	return m, m.toggleStartTask(*tsk)
}

// toggleStartTask starts or stops tsk.
func (m *Model) toggleStartTask(tsk task.Task) tea.Cmd {
	if isJiraTask(&tsk) {
		return m.scheduleJiraTransition(&tsk, "toggle")
	}
	if m.blockJiraAddress(tsk.UUID, "s") {
		return nil
	}
	if tsk.Status == "completed" {
		m.statusMsg = "Cannot start a completed task"
		return nil
	}
	id := tsk.ID
	addr := taskAddress(tsk)
	started := tsk.Start != ""

	var op mutateOp
	label := "Starting…"
	if started {
		op = func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.StopContext(ctx, addr)
		}
		label = "Stopping…"
	} else {
		op = func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.StartContext(ctx, addr)
		}
	}
	return m.scheduleMutateReload(label, mutateMeta{blinkID: id, addr: addr, patch: patchStart(!started)}, op)
}

func (m *Model) handleMarkDone() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		return m, m.scheduleJiraTransition(t, "done")
	}
	if m.blockJiraAction("d") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	return m, m.markTaskDone(*tsk)
}

// markTaskDone submits the done job for tsk and blinks its row; the row
// leaves the list when the blink ends (see startBlink).
func (m *Model) markTaskDone(tsk task.Task) tea.Cmd {
	if isJiraTask(&tsk) {
		return m.scheduleJiraTransition(&tsk, "done")
	}
	if tsk.Status == "completed" {
		m.statusMsg = "Task is already completed"
		return nil
	}
	return m.startBlink(tsk.ID, true)
}

func (m *Model) handleDeleteTask() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("D") {
		return m, nil
	}
	tsk := m.getTaskForDelete()
	if tsk == nil {
		return m, nil
	}
	return m, m.deleteTask(*tsk)
}

// deleteTask schedules the async delete of tsk (and its recurring series).
func (m *Model) deleteTask(tsk task.Task) tea.Cmd {
	if strings.TrimSpace(tsk.UUID) == "" {
		m.showError(fmt.Errorf("task %d has no UUID", tsk.ID))
		return nil
	}
	return m.scheduleDeleteSeries(tsk)
}

// handleOpenURL implements the "o" key. Jira issue URLs take precedence over
// description URLs and file references. For Taskwarrior tasks, URLs precede file
// references: the binding began life as an open-URL action, so a task that
// carries both keeps opening the URL. When no URL is present the description
// and annotations are scanned for an @path/to/file.txt reference, which is
// opened in $EDITOR in the foreground instead.
func (m *Model) handleOpenURL() (tea.Model, tea.Cmd) {
	task := m.getTaskForOpenURL()
	if task == nil {
		return m, nil
	}

	if routeControl(task.UUID, "o").route == routeJira {
		if url := m.jiraIssueURL(task); url != "" {
			return m, openURLCmd(m.browserForURL(url), url, task.ID)
		}
		return m, nil
	}

	if url := findTaskURL(task); url != "" {
		return m, openURLCmd(m.browserForURL(url), url, task.ID)
	}

	if path := findTaskFileRef(task); path != "" {
		return m, openFileInEditorCmd(path, task.ID)
	}

	return m, nil
}

// jiraIssueURL builds the browser address locally from the stable issue identity.
func (m *Model) jiraIssueURL(t *task.Task) string {
	if !isJiraTask(t) || m.jira.settings.Site == "" {
		return ""
	}
	return strings.TrimRight(m.jira.settings.Site, "/") + "/browse/" + url.PathEscape(strings.TrimPrefix(t.UUID, "jira:"))
}

// browserForURL picks the command used to open rawURL. YouTube video links are
// routed to the configured alternative browser (youtubeBrowserCmd) when one is
// set, so videos can play in a browser better suited for them; every other URL
// (and YouTube links when no alternative is configured) uses the default
// browserCmd.
func (m *Model) browserForURL(rawURL string) string {
	if m.youtubeBrowserCmd != "" && isYouTubeURL(rawURL) {
		return m.youtubeBrowserCmd
	}
	return m.browserCmd
}

// isYouTubeURL reports whether rawURL points at a YouTube video link. The host
// is parsed with net/url and matched against youtubeHostRegex so that only the
// real host is considered — a path or query string that merely mentions
// "youtube.com" (e.g. https://example.com/?u=youtube.com) does not match.
func isYouTubeURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return youtubeHostRegex.MatchString(u.Hostname())
}

// findTaskURL returns the first http(s) URL found in the task description, or
// failing that in any annotation.
func findTaskURL(t *task.Task) string {
	if url := urlRegex.FindString(t.Description); url != "" {
		return url
	}
	for _, ann := range t.Annotations {
		if url := urlRegex.FindString(ann.Description); url != "" {
			return url
		}
	}
	return ""
}

// findTaskFileRef returns the resolved path of the first @file reference found
// in the task description, or failing that in any annotation.
func findTaskFileRef(t *task.Task) string {
	if path := extractFileRef(t.Description); path != "" {
		return path
	}
	for _, ann := range t.Annotations {
		if path := extractFileRef(ann.Description); path != "" {
			return path
		}
	}
	return ""
}

// extractFileRef parses a file reference out of text and returns the resolved
// filesystem path (empty when no reference is present). Two forms are accepted:
//
//   - "@path/to/file.txt" (no space) — taken as-is, so a not-yet-existing file
//     can still be opened/created in the editor.
//   - "@ path/to/file.txt" (space after @) — only accepted when the resolved
//     path exists on disk, because "@ word" is common in prose and would
//     otherwise produce false matches.
//
// The no-space form is tried first so it keeps precedence.
func extractFileRef(text string) string {
	if match := fileRefRegex.FindStringSubmatch(text); match != nil {
		if path := resolveFileRefPath(match[2]); path != "" {
			return path
		}
	}
	if match := fileRefSpacedRegex.FindStringSubmatch(text); match != nil {
		if path := resolveFileRefPath(match[2]); path != "" && fileExists(path) {
			return path
		}
	}
	return ""
}

// fileExists reports whether path names an existing filesystem entry. It is the
// guard that disambiguates the "@ path" form from ordinary "@ word" prose.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// resolveFileRefPath cleans up a raw @-reference path. Trailing punctuation
// that commonly abuts a path in prose is trimmed, a leading "~" is expanded to
// the user's home directory, and relative paths are left untouched so the
// editor resolves them against the process working directory.
func resolveFileRefPath(raw string) string {
	raw = strings.TrimRight(raw, ".,;:)")
	if raw == "" {
		return ""
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(raw[1:], "/"))
		}
	}
	return raw
}

func openURLCmd(browserCmd, url string, taskID int) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command(browserCmd, url)
		if err := cmd.Start(); err != nil {
			return openURLDoneMsg{err: fmt.Errorf("opening browser: %w", err)}
		}
		go func() {
			_ = cmd.Wait()
		}()
		return openURLDoneMsg{taskID: taskID}
	}
}

func (m *Model) handleOpenURLDone(msg openURLDoneMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.showError(msg.err)
		return m, nil
	}
	return m, m.startBlink(msg.taskID, false)
}

// openFileInEditorCmd opens path in $EDITOR (falling back to vi) in the
// foreground. It mirrors launchDescriptionEditorCmd: tea.ExecProcess suspends
// the TUI, runs the editor attached to the real terminal, and restores the TUI
// once the editor exits.
func openFileInEditorCmd(path string, taskID int) tea.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	c := exec.Command(editor, path)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr

	return tea.ExecProcess(c, func(err error) tea.Msg {
		return openFileDoneMsg{err: err, taskID: taskID}
	})
}

func (m *Model) handleOpenFileDone(msg openFileDoneMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.showError(fmt.Errorf("editor: %w", msg.err))
		return m, nil
	}
	return m, m.startBlink(msg.taskID, false)
}

func (m *Model) handleUndo() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("U") {
		return m, nil
	}
	if len(m.undoStack) == 0 {
		return m, nil
	}
	return m, m.scheduleUndoAction()
}

func (m *Model) getTaskForDelete() *task.Task {
	if m.showTaskDetail {
		return m.currentDetailTask()
	}
	return m.getTaskAtCursor()
}

func (m *Model) pushUndoAction(label string, restores []undoRestore) {
	if len(restores) == 0 {
		return
	}
	copied := append([]undoRestore(nil), restores...)
	m.undoStack = append(m.undoStack, undoAction{label: label, restores: copied})
}

func isRecurringTask(tsk task.Task) bool {
	return tsk.Parent != "" || tsk.Status == "recurring" || tsk.RType != "" || tsk.Recur != ""
}

func recurringRootUUID(tsk task.Task) string {
	if tsk.Parent != "" {
		return tsk.Parent
	}
	return tsk.UUID
}

func mergeTasksByUUID(tasks []task.Task, selected task.Task) []task.Task {
	seen := make(map[string]struct{}, len(tasks)+1)
	merged := make([]task.Task, 0, len(tasks)+1)
	for _, tsk := range tasks {
		if tsk.UUID == "" {
			continue
		}
		if _, ok := seen[tsk.UUID]; ok {
			continue
		}
		seen[tsk.UUID] = struct{}{}
		merged = append(merged, tsk)
	}
	if selected.UUID != "" {
		if _, ok := seen[selected.UUID]; !ok {
			merged = append(merged, selected)
		}
	}
	return merged
}

func deleteOrder(tasks []task.Task, rootUUID string) []task.Task {
	ordered := make([]task.Task, 0, len(tasks))
	var root []task.Task
	for _, tsk := range tasks {
		if tsk.UUID == rootUUID {
			root = append(root, tsk)
			continue
		}
		ordered = append(ordered, tsk)
	}
	return append(ordered, root...)
}

func undoStatusForTask(tsk task.Task) string {
	if tsk.Status == "" || tsk.Status == "deleted" {
		return "pending"
	}
	return tsk.Status
}

func undoStatus(action undoAction) string {
	if action.label == "delete" && len(action.restores) > 1 {
		return "Tasks restored"
	}
	return "Task restored"
}

func (m *Model) handleSetDueDate() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		m.activateDueEdit(t.ID, t.UUID, t.Due)
		return m, nil
	}
	if m.blockJiraAction("w") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	id := tsk.ID

	m.clearEditingModes()
	m.dueID = id
	m.dueAddr = taskAddress(*tsk)
	m.dueEditing = true
	m.dueDate = time.Now()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleRemoveDueDate() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		return m, m.jiraFieldCommand(t.UUID, "duedate", nil)
	}
	if m.blockJiraAction("W") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	id := tsk.ID
	addr := taskAddress(*tsk)

	// In Taskwarrior, passing an empty value to due: removes the due date
	return m, m.scheduleMutateReload("Removing due…", mutateMeta{blinkID: id, addr: addr, patch: patchDue("")},
		func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.SetDueDateContext(ctx, addr, "")
		})
}

func (m *Model) handleRandomDueDate() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		due := time.Now().AddDate(0, 0, rand.Intn(31)+7).Format("2006-01-02")
		return m, m.jiraFieldCommand(t.UUID, "duedate", due)
	}
	if m.blockJiraAction("r") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	id := tsk.ID
	addr := taskAddress(*tsk)

	days := rand.Intn(31) + 7
	due := time.Now().AddDate(0, 0, days).Format("2006-01-02")

	return m, m.scheduleMutateReload("Setting due…", mutateMeta{blinkID: id, addr: addr, patch: patchDue(due)},
		func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.SetDueDateContext(ctx, addr, due)
		})
}

func (m *Model) handleSetRecurrence() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("R") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	id := tsk.ID

	m.clearEditingModes()
	m.recurID = id
	m.recurAddr = taskAddress(*tsk)
	m.recurSeries = false
	m.recurRoot = ""
	m.recurEditing = true
	m.recurInput.SetValue(tsk.Recur)
	m.recurInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleSetRecurringSeriesRecurrence() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("ctrl+r") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	return m.activateRecurringSeriesRecurrenceEdit(tsk.ID, *tsk)
}

func (m *Model) activateRecurringSeriesRecurrenceEdit(id int, tsk task.Task) (tea.Model, tea.Cmd) {
	if m.blockJiraAddress(tsk.UUID, "ctrl+r") {
		return m, nil
	}
	if !isRecurringTask(tsk) {
		m.statusMsg = "Selected task is not recurring; use R to edit this task"
		return m, nil
	}

	rootUUID := recurringRootUUID(tsk)
	if rootUUID == "" {
		m.showError(fmt.Errorf("recurring task has no root UUID"))
		return m, nil
	}

	m.clearEditingModes()
	m.recurID = id
	m.recurAddr = taskAddress(tsk)
	m.recurSeries = true
	m.recurRoot = rootUUID
	m.recurEditing = true
	m.recurInput.SetValue(tsk.Recur)
	m.recurInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleSetPriority() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		m.activatePriorityEdit(t.ID, t.UUID, t.Priority)
		return m, nil
	}
	if m.blockJiraAction("p") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}

	m.clearEditingModes()
	m.priorityID = tsk.ID
	m.priorityAddr = taskAddress(*tsk)
	m.prioritySelecting = true
	m.priorityIndex = 0
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleAnnotate(replace bool) (tea.Model, tea.Cmd) {
	tsk := m.getTaskForOpenURL()
	if tsk == nil {
		return m, nil
	}
	// On Jira rows A is an alias for a: comments are only added, never
	// replaced wholesale. The A guard stays in force at the field-edit and
	// commit boundaries.
	if isJiraTask(tsk) {
		replace = false
	}
	key := "a"
	if replace {
		key = "A"
	}
	if m.blockJiraAction(key) {
		return m, nil
	}

	m.clearEditingModes()
	m.annotateID = tsk.ID
	m.annotateAddr = taskAddress(*tsk)
	m.annotating = true
	m.replaceAnnotations = replace
	m.annotateInput.Prompt = "annotation: "
	if routeControl(tsk.UUID, key).route == routeJira {
		m.annotateInput.Prompt = "comment: "
	}
	m.annotateInput.SetValue("")
	m.annotateInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleFilter() (tea.Model, tea.Cmd) {
	m.clearEditingModes()
	m.filterEditing = true
	m.filterInput.SetValue(strings.Join(m.filters, " "))
	m.filterInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleToggleAgentFilter() (tea.Model, tea.Cmd) {
	m.filters = toggleTagFilter(m.filters, "agent")
	return m, m.scheduleTaskReload(reloadMeta{})
}

// handleToggleTrackFilter toggles the +track/-track tag filter.
func (m *Model) handleToggleTrackFilter() (tea.Model, tea.Cmd) {
	m.filters = toggleTagFilter(m.filters, "track")
	return m, m.scheduleTaskReload(reloadMeta{})
}

func (m *Model) handleAddTask() (tea.Model, tea.Cmd) {
	m.clearEditingModes()
	m.addingTask = true
	m.addInput.SetValue("")
	m.addInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleEditTags() (tea.Model, tea.Cmd) {
	if t := m.getTaskForOpenURL(); isJiraTask(t) {
		m.activateTagsEdit(t.ID, t.UUID)
		return m, nil
	}
	if m.blockJiraAction("t") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}

	m.clearEditingModes()
	m.tagsID = tsk.ID
	m.tagsAddr = taskAddress(*tsk)
	m.tagsEditing = true
	m.tagsInput.SetValue("")
	m.tagsInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleEditProject() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("J") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}

	m.clearEditingModes()
	m.projID = tsk.ID
	m.projAddr = taskAddress(*tsk)
	m.projEditing = true

	// Get current project value
	task := m.getTaskAtCursor()
	if task != nil {
		m.projInput.SetValue(task.Project)
	} else {
		m.projInput.SetValue("")
	}
	m.projInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleTagToProject() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("T") {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	id := tsk.ID

	// Get the first tag
	if len(tsk.Tags) == 0 {
		// No tags to convert
		return m, nil
	}
	firstTag := tsk.Tags[0]
	addr := taskAddress(*tsk)

	// Set the tag as project, then remove the tag: both mutations run
	// sequentially inside one gated Cmd.
	patch := func(t *task.Task) {
		t.Project = firstTag
		patchTags(nil, []string{firstTag})(t)
	}
	return m, m.scheduleMutateReload("Converting tag…", mutateMeta{blinkID: id, addr: addr, patch: patch},
		func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.SetProjectContext(ctx, addr, firstTag)
		},
		func(ctx context.Context, tw task.Taskwarrior) error {
			return tw.RemoveTagsContext(ctx, addr, []string{firstTag})
		})
}

// handleCommentOrRandomTheme implements the "c" key. On a Jira row c is an
// alias for a (add a comment), as requested for Jira workflows; everywhere
// else it keeps its original random-theme meaning, so Taskwarrior users and
// empty tables see no change. C (reset theme) is unaffected.
func (m *Model) handleCommentOrRandomTheme() (tea.Model, tea.Cmd) {
	if isJiraTask(m.getTaskForOpenURL()) {
		return m.handleAnnotate(false)
	}
	return m.handleRandomTheme()
}

func (m *Model) handleRandomTheme() (tea.Model, tea.Cmd) {
	m.theme = RandomTheme()
	m.applyTheme()
	return m, nil
}

func (m *Model) handleResetTheme() (tea.Model, tea.Cmd) {
	m.theme = m.defaultTheme
	m.applyTheme()
	return m, nil
}

func (m *Model) handleToggleDisco() (tea.Model, tea.Cmd) {
	m.disco = !m.disco
	return m, nil
}

// handleToggleCompactView switches between the full table and the compact
// (Pri, Project, Description, Urg) view, recomputing column widths and
// rebuilding the rows so the change is applied immediately.
func (m *Model) handleToggleCompactView() (tea.Model, tea.Cmd) {
	m.compactView = !m.compactView
	// Drop the existing rows first: computeColumnWidths re-applies the columns,
	// and renderRow panics if it iterates stale rows whose cell count exceeds
	// the new (smaller) column set. Rebuilding happens after the column swap.
	m.tbl.SetRows(nil)
	m.computeColumnWidths()
	rows := m.buildTaskRows(m.tasks)
	m.tbl.SetRows(rows)
	// Clamp the column cursor into range in case it now points past the end.
	if cols := m.tbl.Columns(); len(cols) > 0 {
		m.tbl.SetColumnCursor(m.tbl.ColumnCursor()) // SetColumnCursor clamps to len(cols)-1
	}
	m.updateSelectionHighlight(-1, m.tbl.Cursor(), 0, m.tbl.ColumnCursor())
	if m.compactView {
		m.statusMsg = "Compact view"
	} else {
		m.statusMsg = "Full view"
	}
	return m, nil
}

func (m *Model) handleToggleBlink() (tea.Model, tea.Cmd) {
	m.blinkEnabled = !m.blinkEnabled
	if m.blinkEnabled {
		m.statusMsg = "Blinking enabled"
	} else {
		m.statusMsg = "Blinking disabled"
	}
	return m, nil
}

// handleCycleAutoRefresh cycles the periodic background reload through
// off → 10s → 60s → 5m → 15m → off. Each (re)enable or interval advance
// bumps autoRefreshGen so stale ticks from the previous loop are dropped.
func (m *Model) handleCycleAutoRefresh() (tea.Model, tea.Cmd) {
	if !m.autoRefresh {
		// The cycle always restarts at the shortest interval.
		m.autoRefreshInterval = autoRefreshIntervals[0]
		m.autoRefresh = true
		m.autoRefreshGen++
		m.statusMsg = fmt.Sprintf("Auto-refresh on (every %s)", autoRefreshIntervalLabel(m.autoRefreshInterval))
		return m, autoRefreshCmd(m.autoRefreshInterval, m.autoRefreshGen)
	}
	idx := autoRefreshIntervalIndex(m.autoRefreshInterval)
	if idx+1 < len(autoRefreshIntervals) {
		m.autoRefreshInterval = autoRefreshIntervals[idx+1]
		m.autoRefreshGen++
		m.statusMsg = fmt.Sprintf("Auto-refresh on (every %s)", autoRefreshIntervalLabel(m.autoRefreshInterval))
		return m, autoRefreshCmd(m.autoRefreshInterval, m.autoRefreshGen)
	}
	// The longest interval was reached: turn auto-refresh off.
	m.autoRefresh = false
	m.statusMsg = "Auto-refresh off"
	return m, nil
}

// autoRefreshIntervals is the Z-key cycle: off → each of these → off.
var autoRefreshIntervals = []time.Duration{
	10 * time.Second,
	60 * time.Second,
	5 * time.Minute,
	15 * time.Minute,
}

// autoRefreshIntervalLabel renders a cycle interval compactly
// (10s, 1m, 5m, 15m) instead of Go's 1m0s style.
func autoRefreshIntervalLabel(interval time.Duration) string {
	if interval >= time.Minute && interval%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(interval/time.Minute))
	}
	return fmt.Sprintf("%ds", int(interval/time.Second))
}

// autoRefreshIntervalIndex returns the position of interval in the Z-key
// cycle, or -1 when the interval is unset or custom.
func autoRefreshIntervalIndex(interval time.Duration) int {
	for i, candidate := range autoRefreshIntervals {
		if candidate == interval {
			return i
		}
	}
	return -1
}

func toggleAgentFilter(filters []string) []string {
	return toggleTagFilter(filters, "agent")
}

func toggleTagFilter(filters []string, tag string) []string {
	out := append([]string(nil), filters...)
	for i, filter := range out {
		switch filter {
		case "+" + tag:
			out[i] = "-" + tag
			return out
		case "-" + tag:
			out[i] = "+" + tag
			return out
		}
	}
	return append(out, "+"+tag)
}

func (m *Model) handleToggleAutoFilter() (tea.Model, tea.Cmd) {
	m.filters = toggleTagFilter(m.filters, "auto")
	return m, m.scheduleTaskReload(reloadMeta{})
}

// handleToggleBlockedFilter cycles the blocked-task filter off → +BLOCKED →
// -BLOCKED → off. BLOCKED is a Taskwarrior virtual tag: +BLOCKED lists only
// tasks waiting behind an unfinished dependency, -BLOCKED hides them. The
// filter applies to Taskwarrior rows only and preserves other filters.
func (m *Model) handleToggleBlockedFilter() (tea.Model, tea.Cmd) {
	m.filters = cycleBlockedFilter(m.filters)
	// Schedule first, then set the status message: beginTaskFlight
	// overwrites statusMsg with the busy label, and clearReloadingStatus
	// only resets that label, so a message set after scheduling survives the
	// finished reload.
	cmd := m.scheduleTaskReload(reloadMeta{})
	switch blockedFilterState(m.filters) {
	case "+BLOCKED":
		m.statusMsg = "Showing blocked tasks only"
	case "-BLOCKED":
		m.statusMsg = "Blocked tasks hidden"
	default:
		m.statusMsg = "Blocked filter off"
	}
	return m, cmd
}

// cycleBlockedFilter advances the off → +BLOCKED → -BLOCKED → off cycle,
// preserving all other filters. The returned slice never aliases filters.
func cycleBlockedFilter(filters []string) []string {
	out := append([]string(nil), filters...)
	for i, filter := range out {
		switch filter {
		case "+BLOCKED":
			out[i] = "-BLOCKED"
			return out
		case "-BLOCKED":
			return append(out[:i], out[i+1:]...)
		}
	}
	return append(out, "+BLOCKED")
}

// blockedFilterState reports which leg of the blocked cycle the filters are
// on: "+BLOCKED", "-BLOCKED" or "" when the filter is off.
func blockedFilterState(filters []string) string {
	for _, filter := range filters {
		if filter == "+BLOCKED" || filter == "-BLOCKED" {
			return filter
		}
	}
	return ""
}

func (m *Model) handleJumpToFirstTask() (tea.Model, tea.Cmd) {
	if m.showUltra {
		m.ultraGoHome()
		return m, nil
	}
	return m.handleTableNavigation(tea.KeyPressMsg{Code: tea.KeyHome})
}

func (m *Model) handleRefresh() (tea.Model, tea.Cmd) {
	return m, tea.Batch(m.scheduleTaskReload(reloadMeta{}), m.scheduleJiraReload(true), m.scheduleJiraFilters(true))
}

// completedWindows is the V-key cycle: off → each of these → off.
var completedWindows = []time.Duration{
	24 * time.Hour,
	4 * time.Hour,
	time.Hour,
}

// completedWindowIndex returns the position of window in the V-key cycle, or
// -1 when the window is unset or custom.
func completedWindowIndex(window time.Duration) int {
	for i, candidate := range completedWindows {
		if candidate == window {
			return i
		}
	}
	return -1
}

// handleCycleCompletedWindow cycles the completed-task display window through
// off → 1 day → 4h → 1h → off. Completed tasks inside the window are shown
// alongside the pending ones, dimmed grey with a strikethrough description,
// and sort to the bottom of the list.
func (m *Model) handleCycleCompletedWindow() (tea.Model, tea.Cmd) {
	idx := completedWindowIndex(m.completedWindow)
	if idx+1 < len(completedWindows) {
		m.completedWindow = completedWindows[idx+1]
	} else {
		m.completedWindow = 0
	}
	// Schedule first, then set the status message: beginTaskFlight
	// overwrites statusMsg with the busy label, and clearReloadingStatus
	// only resets that label, so a message set after scheduling survives the
	// finished reload.
	// A nil Cmd only means the reload is deferred behind queued writers; it
	// still runs with the new window.
	cmd := m.scheduleTaskReload(reloadMeta{})
	if m.completedWindow > 0 {
		m.statusMsg = fmt.Sprintf("Showing tasks completed within %s", CompletedWindowLabel(m.completedWindow))
	} else {
		m.statusMsg = "Completed tasks hidden"
	}
	return m, cmd
}

func (m *Model) handleSearch() (tea.Model, tea.Cmd) {
	m.clearEditingModes()
	m.searching = true
	m.searchIndex = 0
	m.searchMatches = nil
	m.searchInput.SetValue("")
	m.searchInput.Focus()
	m.updateTableHeight()
	return m, nil
}

func (m *Model) handleNextSearchMatch() (tea.Model, tea.Cmd) {
	if len(m.searchMatches) == 0 {
		return m, nil
	}

	m.searchIndex = (m.searchIndex + 1) % len(m.searchMatches)
	match := m.searchMatches[m.searchIndex]
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(match.row)
	m.tbl.SetColumnCursor(match.col)
	m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
	return m, nil
}

func (m *Model) handlePrevSearchMatch() (tea.Model, tea.Cmd) {
	if len(m.searchMatches) == 0 {
		return m, nil
	}

	m.searchIndex = (m.searchIndex - 1 + len(m.searchMatches)) % len(m.searchMatches)
	match := m.searchMatches[m.searchIndex]
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(match.row)
	m.tbl.SetColumnCursor(match.col)
	m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
	return m, nil
}

func (m *Model) handleHelpSearch() (tea.Model, tea.Cmd) {
	m.helpSearching = true
	m.helpSearchIndex = 0
	m.helpSearchMatches = nil
	m.helpSearchInput.SetValue("")
	m.helpSearchInput.Focus()
	return m, nil
}

func (m *Model) handleNextHelpSearchMatch() (tea.Model, tea.Cmd) {
	if len(m.helpSearchMatches) == 0 {
		return m, nil
	}

	m.helpSearchIndex = (m.helpSearchIndex + 1) % len(m.helpSearchMatches)
	// In the future, we could add visual indication of current match
	return m, nil
}

func (m *Model) handlePrevHelpSearchMatch() (tea.Model, tea.Cmd) {
	if len(m.helpSearchMatches) == 0 {
		return m, nil
	}

	m.helpSearchIndex = (m.helpSearchIndex - 1 + len(m.helpSearchMatches)) % len(m.helpSearchMatches)
	// In the future, we could add visual indication of current match
	return m, nil
}

func (m *Model) handleShowTaskDetail() (tea.Model, tea.Cmd) {
	id, err := m.getSelectedTaskID()
	if err != nil {
		return m, nil
	}

	if t := m.taskByID(id); t != nil {
		m.showTaskDetail = true
		m.setCurrentTaskDetail(t)
		m.initDetailViewport()
		m.detailSearching = false
		m.detailSearchRegex = nil
		// Select the Description, which is rendered at the top of the view.
		m.detailFieldIndex = m.detailDescriptionFieldIndex()
		m.detailBlinkField = -1
		m.detailBlinkOn = false
		m.detailBlinkCount = 0
		m.detailSearchInput = textinput.New()
		m.detailSearchInput.Placeholder = "Search..."
		m.detailSearchInput.SetWidth(30)
		return m, m.scheduleJiraDetail(t)
	}

	return m, nil
}

// handleEnterOrEdit dispatches to the appropriate inline editor based on the
// column the cursor is on. Shared activation helpers (activatePriorityEdit,
// activateDueEdit, etc.) are defined in detail_handlers.go to avoid duplication
// with the detail-view editing path.
func (m *Model) handleEnterOrEdit() (tea.Model, tea.Cmd) {
	id, err := m.getSelectedTaskID()
	if err != nil {
		// No task selected — toggle expanded-cell panel instead.
		m.cellExpanded = !m.cellExpanded
		m.updateTableHeight()
		return m, nil
	}

	tsk := m.getTaskAtCursor()
	// taskStr extracts a string field from the cursor task, returning ""
	// when no task is selected so activation helpers get a safe zero value.
	taskStr := func(get func(*task.Task) string) string {
		if tsk == nil {
			return ""
		}
		return get(tsk)
	}
	// addr is what mutations for this task will send to the task CLI.
	addr := ""
	if tsk != nil {
		addr = taskAddress(*tsk)
	}

	switch m.displayToLogical(m.tbl.ColumnCursor()) {
	case colPri: // Priority
		m.activatePriorityEdit(id, addr, taskStr(func(t *task.Task) string { return t.Priority }))
	case colDue: // Due date
		m.activateDueEdit(id, addr, taskStr(func(t *task.Task) string { return t.Due }))
	case colRecur: // Recurrence
		m.activateRecurEdit(id, addr, taskStr(func(t *task.Task) string { return t.Recur }))
	case colProject: // Project
		m.activateProjectEdit(id, addr, taskStr(func(t *task.Task) string { return t.Project }))
	case colTags: // Tags
		m.activateTagsEdit(id, addr)
	case colAnnotations: // Annotations or Jira logged work
		if isJiraTask(tsk) {
			return m.handleLogJiraWork()
		}
		return m.activateAnnotationsEdit(id, addr, tsk)
	case colDescription: // Description
		return m.activateDescriptionEdit(id, addr, tsk)
	default:
		// Other columns: toggle expanded-cell panel.
		m.cellExpanded = !m.cellExpanded
		m.updateTableHeight()
	}
	return m, nil
}

func (m *Model) handleTableNavigation(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	var cmd tea.Cmd
	m.tbl, cmd = m.tbl.Update(msg)
	if prevRow != m.tbl.Cursor() || prevCol != m.tbl.ColumnCursor() {
		m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
	}
	return m, cmd
}

// showError displays an error in the status bar
func (m *Model) showError(err error) {
	m.statusMsg = fmt.Sprintf("Error: %v", err)
	// Note: we can't return a Cmd from here, so the error will stay until next update
}

// handleJumpToRandomTask jumps to a random pending task
func (m *Model) handleJumpToRandomTask() (tea.Model, tea.Cmd) {
	// Completed tasks are display-only here; a random jump lands on live work.
	var candidates []int
	for i, tsk := range m.tasks {
		if tsk.Status != "completed" {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		m.statusMsg = "No tasks to jump to"
		return m, nil
	}

	// Pick a random index
	randomIndex := candidates[rand.Intn(len(candidates))]

	// Update cursor position
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(randomIndex)
	m.updateSelectionHighlight(prevRow, randomIndex, prevCol, m.tbl.ColumnCursor())

	// Blink the task to indicate jump
	if randomIndex < len(m.tasks) {
		taskID := m.tasks[randomIndex].ID
		return m, m.startBlink(taskID, false)
	}

	return m, nil
}

// handleJumpToRandomTaskNoDue jumps to a random pending task without a due date
func (m *Model) handleJumpToRandomTaskNoDue() (tea.Model, tea.Cmd) {
	// Find all tasks without due dates; completed tasks are skipped so the
	// jump stays on live work.
	var noDueTasks []int
	for i, tsk := range m.tasks {
		if tsk.Due == "" && tsk.Status != "completed" {
			noDueTasks = append(noDueTasks, i)
		}
	}

	if len(noDueTasks) == 0 {
		m.statusMsg = "No tasks without due date to jump to"
		return m, nil
	}

	// Pick a random task from the no-due list
	randomChoice := rand.Intn(len(noDueTasks))
	randomIndex := noDueTasks[randomChoice]

	// Update cursor position
	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(randomIndex)
	m.updateSelectionHighlight(prevRow, randomIndex, prevCol, m.tbl.ColumnCursor())

	// Blink the task to indicate jump
	if randomIndex < len(m.tasks) {
		taskID := m.tasks[randomIndex].ID
		return m, m.startBlink(taskID, false)
	}

	return m, nil
}
