package ui

import (
	"fmt"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.buetow.org/tasksamurai/internal"
	"git.buetow.org/tasksamurai/internal/task"
	uihelp "git.buetow.org/tasksamurai/internal/ui/help"
)

func (m *Model) renderUltraModus() string {
	tasks := m.ultraTaskList()
	width := m.ultraRenderWidth()

	top := m.ultraStatusLine(m.ultraModeStatus(tasks), width)
	bottom := m.ultraStatusLine(m.ultraCursorStatus(tasks), width)
	overlay, overlayHeight := m.ultraOverlay()

	var lines []string
	lines = append(lines, top)

	if len(tasks) == 0 {
		// No tasks available — render a centered placeholder instead of an empty card area.
		lines = append(lines, m.ultraNoTasksMessage(width, m.ultraCardBudget(top, bottom, overlayHeight)))
	} else {
		lines = append(
			lines,
			m.ultraRenderCards(
				tasks,
				width,
				m.ultraVisibleCursor(tasks),
				m.ultraVisibleStart(len(tasks)),
				m.ultraCardBudget(top, bottom, overlayHeight),
			)...,
		)
	}

	lines = append(lines, bottom)
	if overlay != "" {
		lines = append(lines, overlay)
	}
	return strings.Join(lines, "\n")
}

// ultraNoTasksMessage renders a vertically and horizontally centered "No tasks" message
// sized to fill the available card budget height.
func (m *Model) ultraNoTasksMessage(width, budget int) string {
	msg := lipgloss.NewStyle().
		Width(width).
		Align(lipgloss.Center).
		Foreground(lipgloss.Color("240")).
		Render("No tasks")

	// Pad vertically so the message appears centered in the card area.
	msgHeight := lipgloss.Height(msg)
	paddingTop := (budget - msgHeight) / 2
	if paddingTop < 0 {
		paddingTop = 0
	}

	var lines []string
	emptyLine := lipgloss.NewStyle().Width(width).Render("")
	for range paddingTop {
		lines = append(lines, emptyLine)
	}
	lines = append(lines, msg)
	return strings.Join(lines, "\n")
}

func (m *Model) buildUltraHelpContent() string {
	return uihelp.Render(m.ultraHelpSections(), m.helpPalette(), m.helpSearchRegex)
}

func (m *Model) ultraHelpSections() []uihelp.Section {
	return []uihelp.Section{
		{
			Title: "Navigation",
			Items: []uihelp.Item{
				{Key: "j, k", Desc: "move down/up"},
				{Key: "pgup, pgdn", Desc: "page up/down"},
				{Key: "ctrl+u, ctrl+d", Desc: "half page up/down"},
				{Key: "g, G, " + m.configuredHotkeys().First, Desc: "go to start/end"},
				{Key: "space", Desc: "refresh tasks"},
			},
		},
		{
			Title: "Task Management",
			Items: []uihelp.Item{
				{Key: "Enter, e, E", Desc: "edit selected task"},
				{Key: "o", Desc: "open URL, @file, or Jira issue in browser"},
				{Key: "O<n>", Desc: "list URLs/@files and open the Nth (1-9)"},
				{Key: "s", Desc: "start/stop task"},
				{Key: "d", Desc: "mark task done"},
				{Key: "D", Desc: "delete task/recurring series"},
				{Key: "U", Desc: "undo last done/delete"},
				{Key: "+", Desc: "add new task"},
			},
		},
		{
			Title: "Task Fields",
			Items: []uihelp.Item{
				{Key: "p", Desc: "set priority"},
				{Key: "w", Desc: "set due date"},
				{Key: "W", Desc: "remove due date"},
				{Key: "r", Desc: "set random due date"},
				{Key: "t", Desc: "edit tags"},
				{Key: "a, A", Desc: "add/replace annotations"},
				{Key: "J", Desc: "edit project"},
				{Key: "R", Desc: "edit recurrence"},
				{Key: "ctrl+r", Desc: "edit recurring series recurrence"},
				{Key: m.agentFilterHotkeyLabel(), Desc: "toggle +agent/-agent filter"},
				{Key: m.configuredHotkeys().Auto, Desc: "toggle +auto/-auto filter"},
				{Key: m.configuredHotkeys().Track, Desc: "toggle +track/-track filter"},
				{Key: m.configuredHotkeys().Blocked, Desc: "cycle blocked filter: +BLOCKED → -BLOCKED → off"},
				{Key: m.configuredHotkeys().Source, Desc: "cycle sources: tw/both/jira"},
				{Key: "f", Desc: "change filter"},
				{Key: "F", Desc: "select Jira filter"},
			},
		},
		{
			Title: "Search",
			Items: []uihelp.Item{
				{Key: "/", Desc: "search ultra cards"},
				{Key: "n, N", Desc: "next/previous match"},
				{Key: ":", Desc: "run task command prompt"},
				{Key: ";", Desc: "run task command prompt for selected task"},
			},
		},
		{
			Title: "Appearance",
			Items: []uihelp.Item{
				{Key: "c, C", Desc: "random/reset theme (c comments on Jira issues)"},
				{Key: "x", Desc: "toggle disco mode"},
				{Key: "B", Desc: "toggle blinking"},
				{Key: "v", Desc: "toggle compact view"},
				{Key: "Z", Desc: "cycle auto-refresh interval"},
				{Key: "V", Desc: "cycle completed-task window (1d/4h/1h/off)"},
			},
		},
		{
			Title: "General",
			Items: []uihelp.Item{
				{Key: "H", Desc: "toggle help"},
				{Key: "ctrl+e", Desc: "edit config in $EDITOR and reload it"},
				{Key: "esc", Desc: "close help/input or exit ultra mode"},
				{Key: "q", Desc: "exit ultra mode"},
			},
		},
	}
}

func (m *Model) ultraRenderWidth() int {
	width := m.tbl.Width()
	if width <= 0 {
		return 80
	}
	return width
}

func (m *Model) ultraSearchOverlay() (string, int) {
	if !m.ultraSearching {
		return "", 0
	}

	overlay := lipgloss.NewStyle().
		Foreground(lipgloss.Color("248")).
		PaddingTop(1).
		Render(m.ultraSearchInput.View())
	return overlay, lipgloss.Height(overlay)
}

func (m *Model) ultraCardBudget(top, bottom string, overlayHeight int) int {
	budget := m.windowHeight - lipgloss.Height(top) - lipgloss.Height(bottom) - overlayHeight
	if budget < 0 {
		return 0
	}
	return budget
}

func (m *Model) ultraVisibleStart(total int) int {
	start := m.ultraOffset
	if start < 0 {
		return 0
	}
	if start > total {
		return total
	}
	return start
}

func (m *Model) ultraVisibleCount() int {
	tasks := m.ultraTaskList()
	if len(tasks) == 0 {
		return 0
	}

	width := m.ultraRenderWidth()
	top := m.ultraStatusLine(m.ultraModeStatus(tasks), width)
	bottom := m.ultraStatusLine(m.ultraCursorStatus(tasks), width)
	_, overlayHeight := m.ultraOverlay()

	budget := m.ultraCardBudget(top, bottom, overlayHeight)
	selected := m.ultraVisibleCursor(tasks)
	start := m.ultraVisibleStart(len(tasks))
	return ultraVisibleCountMeasured(len(tasks), start, budget, func(i int) int {
		card := m.renderUltraCard(tasks[i], width, i == selected, m.ultraSearchRegex)
		if card == "" {
			return 0
		}
		return lipgloss.Height(card)
	})
}

func (m *Model) ultraTaskList() []task.Task {
	if m.ultraFiltered == nil {
		return m.tasks
	}

	tasks := make([]task.Task, 0, len(m.ultraFiltered))
	for _, idx := range m.ultraFiltered {
		if idx < 0 || idx >= len(m.tasks) {
			continue
		}
		tasks = append(tasks, m.tasks[idx])
	}
	return tasks
}

func (m *Model) ultraFilteredTaskIDs() []int {
	if m.ultraFiltered == nil {
		return nil
	}

	ids := make([]int, 0, len(m.ultraFiltered))
	for _, idx := range m.ultraFiltered {
		if idx < 0 || idx >= len(m.tasks) {
			continue
		}
		ids = append(ids, m.tasks[idx].ID)
	}
	return ids
}

func (m *Model) rebuildUltraFiltered(ids []int) {
	if m.ultraFiltered == nil {
		return
	}

	indexes := make([]int, 0, len(ids))
	for _, id := range ids {
		if idx := m.taskIndexByID(id); idx >= 0 {
			indexes = append(indexes, idx)
		}
	}
	m.ultraFiltered = indexes
}

func (m *Model) getUltraSelectedTaskID() (int, error) {
	tasks := m.ultraTaskList()
	if len(tasks) == 0 {
		return 0, fmt.Errorf("no ultra tasks available")
	}
	if m.ultraCursor < 0 || m.ultraCursor >= len(tasks) {
		return 0, fmt.Errorf("ultra cursor %d out of range", m.ultraCursor)
	}
	return tasks[m.ultraCursor].ID, nil
}

func (m *Model) ultraTaskIndexByID(id int) int {
	for i, t := range m.ultraTaskList() {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func (m *Model) taskIndexByID(id int) int {
	for i, t := range m.tasks {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func (m *Model) selectTaskByID(id int) bool {
	row := m.taskIndexByID(id)
	if row < 0 {
		return false
	}

	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(row)

	if m.showUltra {
		if ultraRow := m.ultraTaskIndexByID(id); ultraRow >= 0 {
			m.ultraCursor = ultraRow
		}
		m.ultraEnsureVisible()
	}

	if prevRow != m.tbl.Cursor() || prevCol != m.tbl.ColumnCursor() {
		m.updateSelectionHighlight(prevRow, m.tbl.Cursor(), prevCol, m.tbl.ColumnCursor())
	}
	return true
}

func (m *Model) reconcileUltraSelection() {
	if !m.showUltra {
		return
	}

	if m.ultraFocusedID != 0 {
		if m.ultraTaskIndexByID(m.ultraFocusedID) >= 0 {
			_ = m.selectTaskByID(m.ultraFocusedID)
			m.ultraFocusedID = 0
			m.ultraEnsureVisible()
			return
		}
		m.ultraFocusedID = 0
	}

	m.ultraEnsureVisible()
	m.syncUltraTableSelection()
}

func (m *Model) syncUltraTableSelection() {
	tasks := m.ultraTaskList()
	cursor := m.ultraVisibleCursor(tasks)
	if cursor < 0 {
		return
	}

	row := m.taskIndexByID(tasks[cursor].ID)
	if row < 0 {
		return
	}

	prevRow := m.tbl.Cursor()
	prevCol := m.tbl.ColumnCursor()
	m.tbl.SetCursor(row)
	m.updateSelectionHighlight(prevRow, row, prevCol, m.tbl.ColumnCursor())
}

func (m *Model) ultraOverlay() (string, int) {
	overlay, overlayHeight := m.ultraSearchOverlay()

	inputOverlay := m.ultraInputOverlay()
	if inputOverlay != "" {
		if overlay != "" {
			overlay += "\n" + inputOverlay
			overlayHeight += lipgloss.Height(inputOverlay)
		} else {
			overlay = inputOverlay
			overlayHeight = lipgloss.Height(inputOverlay)
		}
	}

	return overlay, overlayHeight
}

func (m *Model) ultraInputOverlay() string {
	switch {
	case m.jira.picker.open:
		return m.jiraFilterPickerView()
	case m.worklog.editing:
		return m.worklog.input.View()
	case m.annotating:
		return m.annotateInput.View()
	case m.dueEditing:
		return m.dueView(true)
	case m.prioritySelecting:
		return m.priorityView(true)
	case m.descEditing:
		return m.descInput.View()
	case m.tagsEditing:
		return m.tagsInput.View()
	case m.recurEditing:
		return m.recurInput.View()
	case m.projEditing:
		return m.projInput.View()
	case m.filterEditing:
		return m.filterInput.View()
	case m.addingTask:
		return m.addInput.View()
	case m.searching:
		return m.searchInput.View()
	case m.shellActive:
		return m.shellInput.View()
	default:
		return ""
	}
}

// ultraVisibleCursor treats ultraCursor as a cursor within the visible ultra task list.
func (m *Model) ultraVisibleCursor(tasks []task.Task) int {
	if len(tasks) == 0 {
		return -1
	}
	if m.ultraCursor < 0 {
		return 0
	}
	if m.ultraCursor >= len(tasks) {
		return len(tasks) - 1
	}
	return m.ultraCursor
}

func (m *Model) ultraStatusLine(text string, width int) string {
	return lipgloss.NewStyle().
		Foreground(lipgloss.Color(m.theme.StatusFG)).
		Background(lipgloss.Color(m.theme.StatusBG)).
		Width(width).
		Render(text)
}

func (m *Model) ultraModeStatus(tasks []task.Task) string {
	filter := "all"
	if m.ultraSearching {
		if query := strings.TrimSpace(m.ultraSearchInput.Value()); query != "" {
			filter = query
		} else if m.ultraSearchRegex != nil {
			filter = m.ultraSearchRegex.String()
		} else if m.ultraFiltered != nil {
			filter = "filtered"
		}
	} else if m.ultraSearchRegex != nil {
		filter = m.ultraSearchRegex.String()
	} else if m.ultraFiltered != nil {
		filter = "filtered"
	}
	// Mirror the normal-mode title format so the app name is always visible,
	// with "(ultra)" appended to distinguish the view.
	title := fmt.Sprintf("Task Samurai %s (ultra)", internal.Version)
	if len(m.filters) > 0 {
		title += " | filter: " + strings.Join(m.filters, " ")
	}
	if m.autoRefresh {
		interval := m.autoRefreshInterval
		if interval <= 0 {
			interval = autoRefreshDefaultInterval
		}
		title += fmt.Sprintf(" | auto-refresh: on (%s)", autoRefreshIntervalLabel(interval))
	}
	if m.completedWindow > 0 {
		title += fmt.Sprintf(" | completed: on (%s)", CompletedWindowLabel(m.completedWindow))
	}
	return fmt.Sprintf("%s | search: %s | %d tasks", title, filter, len(tasks))
}

func (m *Model) ultraSearchText(t task.Task) string {
	return ultraJoinSections(
		m.ultraStatusText(t),
		ultraOrDash(strings.TrimSpace(t.Description)),
		m.ultraAnnotationsSearchText(t),
	)
}

func (m *Model) ultraFilteredIndexes(re *regexp.Regexp) []int {
	if re == nil {
		return nil
	}

	indexes := make([]int, 0, len(m.tasks))
	for i, t := range m.tasks {
		if re.MatchString(m.ultraSearchText(t)) {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

// handleUltraSearchMode handles keystrokes while the ultra search input is open.
// Results are filtered live on every keystroke; Enter confirms (keeps the
// filter, closes the input); Esc cancels (clears the filter, closes the input).
// The search term is treated as a regular expression.
func (m *Model) handleUltraSearchMode(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		// Empty input clears the filter; non-empty confirms and keeps it.
		if strings.TrimSpace(m.ultraSearchInput.Value()) == "" {
			m.clearUltraSearchState()
		}
		m.ultraSearching = false
		m.ultraSearchInput.Blur()
		return m, nil
	case "esc":
		// Cancel: clear the filter and close the search input.
		m.ultraSearching = false
		m.ultraSearchInput.SetValue("")
		m.ultraSearchInput.Blur()
		m.clearUltraSearchState()
		return m, nil
	}

	// Forward the keystroke to the text input widget.
	var cmd tea.Cmd
	m.ultraSearchInput, cmd = m.ultraSearchInput.Update(msg)

	// Recompile and refilter on every change for live results.
	m.ultraApplySearch(m.ultraSearchInput.Value())
	return m, cmd
}

// ultraApplySearch compiles value as a case-insensitive regex and updates the
// filtered task index. The pattern is automatically wrapped with (?i) so plain
// text searches like "foo" match "Foo" and "FOO" without extra effort. Explicit
// flags (e.g. (?-i)) in the pattern override this default. If value is empty
// the filter is cleared. If the regex is invalid (e.g. mid-typing an incomplete
// pattern) the existing filter is left unchanged so the display does not flicker.
func (m *Model) ultraApplySearch(value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		m.clearUltraSearchState()
		return
	}
	// Prepend (?i) for case-insensitive matching unless the user already
	// supplied inline flags (patterns starting with "(?" opt in explicitly).
	pattern := value
	if !strings.HasPrefix(pattern, "(?") {
		pattern = "(?i)" + pattern
	}
	re, err := compileAndCacheRegex(pattern)
	if err != nil {
		// Keep the previous filter while the regex is incomplete.
		return
	}
	m.ultraSearchRegex = re
	m.ultraFiltered = m.ultraFilteredIndexes(re)
	m.ultraCursor = 0
	m.ultraOffset = 0
}

func (m *Model) ultraMoveSearchMatch(delta int) {
	if len(m.ultraFiltered) == 0 {
		return
	}

	m.ultraMoveCursor(delta)
}

// ultraCursorStatus renders the bottom ultra status line: the cursor
// position, followed by a pending "O" pick prompt so the pick is never
// invisible in ultra (which has no table status bar).
func (m *Model) ultraCursorStatus(tasks []task.Task) string {
	pos := fmt.Sprintf("0/%d", len(tasks))
	if cursor := m.ultraVisibleCursor(tasks); cursor >= 0 {
		pos = fmt.Sprintf("%d/%d", cursor+1, len(tasks))
	}
	if m.openPick.active() {
		return pos + " | " + m.visibleStatusMsg()
	}
	return pos
}

func (m *Model) ultraIDText(t task.Task) string {
	if t.IDText != "" || t.Status == "completed" {
		return m.taskIDLabel(&t)
	}
	return fmt.Sprintf("#%d", t.ID)
}

// ultraStatusText returns the plain-text representation of the consolidated
// status line for search indexing. Priority is omitted when unset.
func (m *Model) ultraStatusText(t task.Task) string {
	idText := m.ultraIDText(t)
	parts := []string{idText}
	if t.Priority != "" {
		parts = append(parts, t.Priority)
	}
	parts = append(parts,
		ultraOrDash(t.Status),
		fmt.Sprintf("%.1f", t.Urgency),
		"due: "+ultraDueValue(m, t.Due),
	)
	if !isJiraTask(&t) {
		parts = append(parts, "proj: "+ultraOrDash(t.Project))
	}
	if tags := taskDisplayTags(t); len(tags) > 0 || !isJiraTask(&t) {
		parts = append(parts, "tags: "+ultraOrDash(strings.Join(tags, " ")))
	}
	if isJiraTask(&t) {
		parts = append(parts, "logged: "+formatWorkTime(t.JiraTimeSpent))
	}
	return strings.Join(parts, " | ")
}

func (m *Model) ultraDescriptionLines(t task.Task, width int) []string {
	text := t.Description
	if text == "" {
		text = "-"
	}

	// No leading indent — keep description flush with the card edge for a compact layout.
	return wordWrap(text, ultraBodyWidth(width))
}

func (m *Model) ultraDescriptionText(t task.Task, width int) string {
	return strings.Join(m.ultraDescriptionLines(t, width), "\n")
}

func (m *Model) ultraAnnotationsLines(t task.Task, width int) []string {
	if len(t.Annotations) == 0 {
		return nil
	}

	bodyWidth := ultraBodyWidth(width)
	var lines []string
	for _, ann := range t.Annotations {
		text := fmt.Sprintf("[%s] %s", m.formatTaskDate(ann.Entry), ultraOrDash(strings.TrimSpace(ann.Description)))
		// No indent on continuation lines — keep annotations flush for a compact layout.
		lines = append(lines, wordWrap(text, bodyWidth)...)
	}
	return lines
}

func (m *Model) ultraAnnotationsText(t task.Task, width int) string {
	return strings.Join(m.ultraAnnotationsLines(t, width), "\n")
}

func (m *Model) ultraAnnotationsSearchText(t task.Task) string {
	if len(t.Annotations) == 0 {
		return ""
	}

	lines := make([]string, 0, len(t.Annotations))
	for _, ann := range t.Annotations {
		line := fmt.Sprintf("[%s] %s", m.formatTaskDate(ann.Entry), ultraOrDash(strings.TrimSpace(ann.Description)))
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// renderUltraCard assembles the card sections and applies the outer selection style.
// bg is threaded through all inner render calls so that ANSI resets emitted by
// per-field styles do not expose the terminal-default black background inside a
// selected (grey) card.
func (m *Model) renderUltraCard(t task.Task, width int, selected bool, re *regexp.Regexp) string {
	bg := ""
	if selected {
		bg = m.theme.SelectedBG
	}

	// Single status line (ID, priority, status, urgency, due, proj, tags)
	// followed by description and annotations — no blank lines between sections.
	card := ultraJoinSections(
		m.renderUltraStatusWithRegex(t, width, re, bg),
		m.renderUltraDescriptionWithRegex(t, width, re, bg),
		m.renderUltraAnnotationsWithRegex(t, width, re, bg),
	)
	if card == "" {
		return ""
	}
	if m.isPendingWrite(t) {
		// Same meaning as the faint table row: not written to Taskwarrior yet.
		lines := strings.SplitN(card, "\n", 2)
		lines[0] = "… " + lines[0]
		card = strings.Join(lines, "\n")
	}
	blink := m.blinkID != 0 && m.blinkOn && t.ID == m.blinkID
	if blink {
		lines := strings.SplitN(card, "\n", 2)
		lines[0] = "! " + lines[0]
		card = strings.Join(lines, "\n")
	}
	return ultraCardStyle(m.theme, width, selected, blink).Render(card)
}

// renderUltraStatus renders the consolidated single-line card status (no selection bg).
func (m *Model) renderUltraStatus(t task.Task, width int) string {
	return m.renderUltraStatusWithRegex(t, width, m.ultraSearchRegex, "")
}

// renderUltraDescription renders the wrapped task description body (no selection bg).
func (m *Model) renderUltraDescription(t task.Task, width int) string {
	return m.renderUltraDescriptionWithRegex(t, width, m.ultraSearchRegex, "")
}

// renderUltraAnnotations renders wrapped annotation lines with timestamps (no selection bg).
func (m *Model) renderUltraAnnotations(t task.Task, width int) string {
	return m.renderUltraAnnotationsWithRegex(t, width, m.ultraSearchRegex, "")
}

// renderUltraStatusWithRegex renders a single consolidated status line:
//
//	#ID [pri] | status | urgency | due: X | proj: X | tags: X
//
// Priority is omitted when unset. When the task is started, the ID badge
// gets a yellow background with black text for a subtle "in progress" cue
// without flooding the whole card with colour.
// Age, recur, and start are omitted for compactness.
func (m *Model) renderUltraStatusWithRegex(t task.Task, width int, re *regexp.Regexp, bg string) string {
	_ = width
	completed := t.Status == "completed"
	idText := m.ultraIDText(t)
	statusText := ultraOrDash(t.Status)
	urgencyText := fmt.Sprintf("%.1f", t.Urgency)
	due := ultraDueValue(m, t.Due)
	if completed {
		// No overdue highlighting on a finished task (mirrors the table view).
		due = ultraOrDash(formatDueText(t.Due))
	}
	project := ultraOrDash(t.Project)
	tags := ultraOrDash(strings.Join(taskDisplayTags(t), " "))

	// Build plain-text line for whole-line search matching.
	// Priority badges render as 3-char pills (Width(3)+Center) in the styled
	// path, so pad the plain text to match for consistent ANSI-stripped output.
	plainParts := []string{idText}
	if t.Priority == "H" || t.Priority == "M" || t.Priority == "L" {
		plainParts = append(plainParts, " "+t.Priority+" ")
	}
	plainParts = append(plainParts, statusText, urgencyText,
		"due: "+due)
	if !isJiraTask(&t) {
		plainParts = append(plainParts, "proj: "+project)
	}
	if len(taskDisplayTags(t)) > 0 || !isJiraTask(&t) {
		plainParts = append(plainParts, "tags: "+tags)
	}
	if isJiraTask(&t) {
		plainParts = append(plainParts, "logged: "+formatWorkTime(t.JiraTimeSpent))
	}
	line := strings.Join(plainParts, " | ")

	// Fall back to whole-line rendering when the regex spans a separator or a
	// full "key: value" pair that can't be matched by individual field checks.
	if re != nil && re.MatchString(line) && !ultraRegexMatchesAny(re,
		idText, t.Priority, statusText, urgencyText, due, project, tags,
	) {
		return m.renderUltraSearchLine(line, lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("253")), re, bg)
	}

	sep := ultraFieldSep(bg)

	// ID badge: yellow bg + black text when the task is started; a dim check
	// mark when completed; otherwise bold white.
	var idStyle lipgloss.Style
	switch {
	case completed:
		idStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(m.theme.CompletedFG))
	case t.Start != "":
		idStyle = lipgloss.NewStyle().Bold(true).
			Foreground(lipgloss.Color("0")).
			Background(lipgloss.Color(m.theme.UltraStartedBG))
	default:
		idStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("253"))
	}
	// Don't pass bg into the started ID badge — it has its own background.
	idRendered := idStyle.Render(idText)
	if re != nil && re.MatchString(idText) {
		idRendered = idStyle.Render(m.highlightMatches(idText, re))
	}

	statusFG := lipgloss.Color("246")
	urgencyFG := lipgloss.Color("214")
	if completed {
		// Dim the whole status line of a finished task so it reads as
		// archived, mirroring the grey completed rows of the table view.
		statusFG = lipgloss.Color(m.theme.CompletedFG)
		urgencyFG = lipgloss.Color(m.theme.CompletedFG)
	}
	status := m.ultraStyledText(re, lipgloss.NewStyle().Foreground(statusFG), statusText, bg)
	urgency := m.ultraStyledText(re, lipgloss.NewStyle().Foreground(urgencyFG), urgencyText, bg)

	parts := []string{idRendered}
	// Only include priority when it is actually set (H/M/L).
	if t.Priority != "" {
		priorityText := t.Priority
		priorityStyle := ultraPriorityStyle(m.theme, t.Priority)
		if completed {
			// Plain dim priority instead of the colour pill (mirrors the
			// table view, which drops the pill on finished tasks).
			priorityStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(m.theme.CompletedFG))
		}
		parts = append(parts, m.ultraStyledText(re, priorityStyle, priorityText, ""))
	}
	parts = append(parts,
		status, urgency,
		m.ultraKeyValue(re, "due", due, bg),
	)
	if !isJiraTask(&t) {
		parts = append(parts, m.ultraKeyValue(re, "proj", project, bg))
	}
	if len(taskDisplayTags(t)) > 0 || !isJiraTask(&t) {
		parts = append(parts, m.ultraKeyValue(re, "tags", tags, bg))
	}
	if isJiraTask(&t) {
		parts = append(parts, m.ultraKeyValue(re, "logged", formatWorkTime(t.JiraTimeSpent), bg))
	}
	return strings.Join(parts, sep)
}

func (m *Model) renderUltraDescriptionWithRegex(t task.Task, width int, re *regexp.Regexp, bg string) string {
	// Brighter foreground ("253") than annotations to give description visual priority.
	style := lipgloss.NewStyle().Foreground(lipgloss.Color("253"))
	if t.Status == "completed" {
		// Completed-task indicator: dim grey with a strikethrough, so a
		// finished task reads at a glance as done even out of the corner of
		// the eye.
		style = lipgloss.NewStyle().Foreground(lipgloss.Color(m.theme.CompletedFG)).Strikethrough(true)
	}
	if bg != "" {
		style = style.Background(lipgloss.Color(bg))
	}
	var lines []string
	for _, line := range m.ultraDescriptionLines(t, width) {
		if re != nil && re.MatchString(line) {
			line = m.highlightMatches(line, re)
		}
		lines = append(lines, style.Render(line))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderUltraAnnotationsWithRegex(t task.Task, width int, re *regexp.Regexp, bg string) string {
	lines := m.ultraAnnotationsLines(t, width)
	if len(lines) == 0 {
		return ""
	}

	// Dimmer than description ("244") to visually subordinate annotations.
	style := lipgloss.NewStyle().Foreground(lipgloss.Color("244")).Italic(true)
	if bg != "" {
		style = style.Background(lipgloss.Color(bg))
	}
	for i, line := range lines {
		if re != nil && re.MatchString(line) {
			line = m.highlightMatches(line, re)
		}
		lines[i] = style.Render(line)
	}
	return strings.Join(lines, "\n")
}

// ultraSeparator returns a full-width dim line used between cards.
func ultraSeparator(width int) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("237")).Render(strings.Repeat("─", width))
}

func (m *Model) ultraRenderCards(tasks []task.Task, width, selected, start, cardBudget int) []string {
	if start < 0 {
		start = 0
	}
	if start > len(tasks) {
		start = len(tasks)
	}

	sep := ultraSeparator(width)
	var lines []string
	used := 0
	for i := start; i < len(tasks); i++ {
		card := m.renderUltraCard(tasks[i], width, i == selected, m.ultraSearchRegex)
		if card == "" {
			continue
		}

		// Every card after the first costs one extra line for the separator.
		sepHeight := 0
		if len(lines) > 0 {
			sepHeight = 1
		}
		remaining := cardBudget - used - sepHeight
		if remaining <= 0 {
			break
		}

		cardLines := strings.Split(card, "\n")
		if sepHeight > 0 {
			lines = append(lines, sep)
			used++
		}

		if len(cardLines) > remaining {
			// The card does not fully fit: fill the remaining screen space with
			// its first lines instead of leaving a gap at the bottom, so huge
			// descriptions no longer blank out a third of the view.
			lines = append(lines, ultraClipCardLines(cardLines, remaining, width)...)
			used += remaining
			break
		}

		lines = append(lines, cardLines...)
		used += len(cardLines)
	}
	return lines
}

// ultraClipCardLines returns the first maxLines lines of a card that is
// taller than the space left on screen. The last returned line is cut by one
// cell and ends with "…" so a card sliced by the screen edge reads as
// continuing below the fold rather than complete. Card lines are padded to
// width by the card style and ansi.Truncate preserves ANSI styling, so
// selected cards keep their background colour up to the ellipsis.
func ultraClipCardLines(cardLines []string, maxLines, width int) []string {
	if maxLines <= 0 {
		return nil
	}
	if len(cardLines) <= maxLines {
		return cardLines
	}
	clipped := make([]string, maxLines)
	copy(clipped, cardLines[:maxLines-1])
	clipped[maxLines-1] = ansi.Truncate(cardLines[maxLines-1], width-1, "…")
	return clipped
}

// ultraStyledText renders text with style, applying bg as the background so
// ANSI resets emitted by the inner Render call do not expose the terminal
// default (black) inside a selected card.
func (m *Model) ultraStyledText(re *regexp.Regexp, style lipgloss.Style, text, bg string) string {
	if bg != "" {
		style = style.Background(lipgloss.Color(bg))
	}
	if re != nil && re.MatchString(text) {
		text = m.highlightMatches(text, re)
	}
	return style.Render(ultraOrDash(text))
}

// renderUltraSearchLine renders a full-line search match, applying bg when set.
func (m *Model) renderUltraSearchLine(text string, style lipgloss.Style, re *regexp.Regexp, bg string) string {
	if bg != "" {
		style = style.Background(lipgloss.Color(bg))
	}
	if re != nil && re.MatchString(text) {
		text = m.highlightMatches(text, re)
	}
	return style.Render(text)
}

// ultraFieldSep returns the field separator with bg applied so it stays on the
// card background even between styled spans.
func ultraFieldSep(bg string) string {
	sep := " | "
	if bg != "" {
		return lipgloss.NewStyle().Background(lipgloss.Color(bg)).Render(sep)
	}
	return sep
}

func (m *Model) ultraKeyValue(re *regexp.Regexp, label, value, bg string) string {
	labelStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(m.theme.HeaderFG))
	valueStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	// The space between label and value must also carry bg; a plain " " would
	// expose the terminal default (black) between the two styled spans.
	space := lipgloss.NewStyle().Background(lipgloss.Color(bg)).Render(" ")
	if bg == "" {
		space = " "
	}
	return m.ultraStyledText(re, labelStyle, label+":", bg) + space + m.ultraStyledText(re, valueStyle, value, bg)
}

func ultraCardStyle(theme Theme, width int, selected, blink bool) lipgloss.Style {
	style := lipgloss.NewStyle().Width(width)
	if selected {
		style = style.Foreground(lipgloss.Color(theme.SelectedFG)).Background(lipgloss.Color(theme.SelectedBG))
	}
	if blink {
		style = style.Bold(true).Reverse(true)
	}
	return style
}

func ultraPriorityStyle(theme Theme, priority string) lipgloss.Style {
	// Width(3) so the badge reads as a pill rather than a single character.
	style := lipgloss.NewStyle().Width(3).Align(lipgloss.Center).Bold(true).Foreground(lipgloss.Color("255"))
	switch priority {
	case "H":
		return style.Background(lipgloss.Color(theme.PrioHighBG))
	case "M":
		return style.Background(lipgloss.Color(theme.PrioMedBG))
	case "L":
		return style.Background(lipgloss.Color(theme.PrioLowBG))
	}
	// No priority — render dimly without a badge background.
	return lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
}

func ultraJoinSections(sections ...string) string {
	return ultraJoinSectionsWithBlank("", sections...)
}

// ultraJoinSectionsWithBlank joins non-empty sections separated by blankLine.
// When blankLine is a styled empty string (e.g. with a background colour),
// the inter-section gap carries that style instead of falling back to the
// terminal default. A blankLine of "" means no separator — sections are joined
// with a plain newline for a compact, gap-free layout.
func ultraJoinSectionsWithBlank(blankLine string, sections ...string) string {
	var parts []string
	for _, sec := range sections {
		if sec == "" {
			continue
		}
		if len(parts) > 0 && blankLine != "" {
			// Only insert the blank line when one was explicitly provided.
			parts = append(parts, blankLine)
		}
		parts = append(parts, sec)
	}
	return strings.Join(parts, "\n")
}

func ultraRegexMatchesAny(re *regexp.Regexp, parts ...string) bool {
	if re == nil {
		return false
	}
	for _, part := range parts {
		if re.MatchString(part) {
			return true
		}
	}
	return false
}

func ultraBodyWidth(width int) int {
	if width <= 2 {
		return 20
	}
	w := width - 2
	if w < 20 {
		return 20
	}
	return w
}

func ultraTaskAge(entry string) string {
	if age, ok := taskAgeText(entry); ok {
		return age
	}
	if entry == "" {
		return "-"
	}
	return entry
}

func ultraOrDash(text string) string {
	if strings.TrimSpace(text) == "" {
		return "-"
	}
	return text
}

func ultraDueValue(m *Model, due string) string {
	val := m.formatDue(due, 0)
	return ultraOrDash(val)
}

func (m *Model) ultraCardMetrics(tasks []task.Task) (int, []int) {
	width := m.ultraRenderWidth()
	top := m.ultraStatusLine(m.ultraModeStatus(tasks), width)
	bottom := m.ultraStatusLine(m.ultraCursorStatus(tasks), width)
	_, overlayHeight := m.ultraOverlay()

	budget := m.ultraCardBudget(top, bottom, overlayHeight)
	selected := m.ultraVisibleCursor(tasks)
	heights := make([]int, len(tasks))
	for i, t := range tasks {
		heights[i] = m.ultraCardHeight(t, width, i == selected)
	}
	return budget, heights
}

// ultraHeightKey identifies everything a card's rendered height depends on.
type ultraHeightKey struct {
	width                    int
	selected, blink, pending bool
	search                   string
	task                     string
}

// ultraCardHeight returns the rendered height of t's card, from a cache.
// Scrolling needs the height of every card, and rendering all of them with
// lipgloss on each cursor move made j/k stall on long lists: that was the one
// place where the UI goroutine itself was slow. The cache is keyed by the
// card's full input, so an edited task simply misses; it is emptied whenever
// the task list is replaced (processTasks) so it cannot grow without bound.
func (m *Model) ultraCardHeight(t task.Task, width int, selected bool) int {
	key := ultraHeightKey{
		width:    width,
		selected: selected,
		blink:    m.blinkID != 0 && m.blinkOn && t.ID == m.blinkID,
		pending:  m.isPendingWrite(t),
		task:     fmt.Sprintf("%+v", t),
	}
	if m.ultraSearchRegex != nil {
		key.search = m.ultraSearchRegex.String()
	}
	if height, ok := m.ultraHeights[key]; ok {
		return height
	}
	height := 0
	if card := m.renderUltraCard(t, width, selected, m.ultraSearchRegex); card != "" {
		height = lipgloss.Height(card)
	}
	if m.ultraHeights == nil {
		m.ultraHeights = make(map[ultraHeightKey]int)
	}
	m.ultraHeights[key] = height
	return height
}

func ultraVisibleCountFrom(heights []int, start, budget int) int {
	return ultraVisibleCountMeasured(len(heights), start, budget, func(i int) int {
		return heights[i]
	})
}

func ultraVisibleCountMeasured(total, start, budget int, heightAt func(int) int) int {
	if budget <= 0 || start < 0 || start >= total {
		return 0
	}

	used := 0
	count := 0
	for i := start; i < total; i++ {
		height := heightAt(i)
		if height <= 0 {
			continue
		}

		if count > 0 {
			if used+1+height > budget {
				break
			}
			used++
		} else if height > budget {
			break
		}

		if used+height > budget {
			break
		}

		used += height
		count++
	}
	return count
}

func ultraOffsetToShowCursor(heights []int, cursor, budget int) int {
	if budget <= 0 || cursor < 0 || cursor >= len(heights) || heights[cursor] > budget {
		return cursor
	}

	used := heights[cursor]
	if used <= 0 {
		return cursor
	}

	start := cursor
	for i := cursor - 1; i >= 0; i-- {
		height := heights[i]
		if height <= 0 {
			continue
		}
		if used+1+height > budget {
			break
		}
		used += 1 + height
		start = i
	}
	return start
}

func (m *Model) ultraEnsureVisible() {
	tasks := m.ultraTaskList()
	if len(tasks) == 0 {
		m.ultraCursor = 0
		m.ultraOffset = 0
		return
	}

	if m.ultraCursor < 0 {
		m.ultraCursor = 0
	}
	if m.ultraCursor >= len(tasks) {
		m.ultraCursor = len(tasks) - 1
	}
	if m.ultraOffset < 0 {
		m.ultraOffset = 0
	}
	if m.ultraOffset >= len(tasks) {
		m.ultraOffset = len(tasks) - 1
	}

	budget, heights := m.ultraCardMetrics(tasks)
	visible := ultraVisibleCountFrom(heights, m.ultraVisibleStart(len(tasks)), budget)
	if visible <= 0 {
		m.ultraOffset = m.ultraCursor
		return
	}

	start := m.ultraVisibleStart(len(tasks))
	end := start + visible - 1
	if m.ultraCursor < start {
		m.ultraOffset = m.ultraCursor
		return
	}
	if m.ultraCursor > end {
		m.ultraOffset = ultraOffsetToShowCursor(heights, m.ultraCursor, budget)
	}
}

// handleUltraMode handles keyboard input in ultra mode.
func (m *Model) handleUltraMode(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if handled, model, cmd := m.handleSharedKey(msg.String(), keyBindingUltra, m.ultraSharedKeyHandlers()); handled {
		return model, cmd
	}

	switch msg.String() {
	case "u":
		cursor := m.ultraCursor
		m.leaveUltraMode()
		m.ultraStartup = false
		// Sync the table cursor to the task we were on in ultra mode.
		tasks := m.ultraTaskList()
		if cursor >= 0 && cursor < len(tasks) {
			m.tbl.SetCursor(cursor)
		}
		return m, nil
	case "/":
		m.ultraSearching = true
		m.ultraSearchInput.SetValue("")
		m.ultraSearchInput.Focus()
		return m, nil
	case "j", "down":
		m.ultraMoveCursor(1)
	case "k", "up":
		m.ultraMoveCursor(-1)
	case "n":
		m.ultraMoveSearchMatch(1)
	case "N":
		m.ultraMoveSearchMatch(-1)
	case "pgdn", "pgdown":
		m.ultraMoveCursor(m.ultraVisibleCount())
	case "pgup", "b":
		m.ultraMoveCursor(-m.ultraVisibleCount())
	case "ctrl+d":
		m.ultraMoveCursor(m.ultraVisibleCount() / 2)
	case "ctrl+u":
		m.ultraMoveCursor(-m.ultraVisibleCount() / 2)
	case "g", "home":
		m.ultraGoHome()
	case "G", "end":
		m.ultraGoEnd()
	case "enter":
		if isJiraTask(m.getTaskForOpenURL()) {
			if _, ok := m.ultraPrepareSelectedTask(); ok {
				return m.handleShowTaskDetail()
			}
			return m, nil
		}
		return m.handleUltraEditTask()
	}
	return m, nil
}

func (m *Model) ultraMoveCursor(delta int) {
	m.ultraFocusedID = 0

	tasks := m.ultraTaskList()
	last := len(tasks) - 1
	if last >= 0 {
		m.ultraCursor += delta
		if m.ultraCursor < 0 {
			m.ultraCursor = 0
		}
		if m.ultraCursor > last {
			m.ultraCursor = last
		}
	}

	m.ultraEnsureVisible()
}

func (m *Model) ultraGoHome() {
	m.ultraFocusedID = 0
	m.ultraCursor = 0
	m.ultraOffset = 0
}

func (m *Model) ultraGoEnd() {
	m.ultraFocusedID = 0

	tasks := m.ultraTaskList()
	if last := len(tasks) - 1; last >= 0 {
		m.ultraCursor = last
	} else {
		m.ultraCursor = 0
	}

	m.ultraEnsureVisible()
}

func (m *Model) ultraClearFocusedID() {
	m.ultraFocusedID = 0
}

func (m *Model) clearUltraSearchState() {
	m.ultraSearchRegex = nil
	m.ultraFiltered = nil
	m.ultraCursor = 0
	m.ultraOffset = 0
}

func (m *Model) leaveUltraMode() {
	m.ultraClearFocusedID()
	m.showUltra = false
	m.ultraSearchInput.SetValue("")
	m.clearUltraSearchState()
}

func (m *Model) handleUltraExitKey(quit bool) (tea.Model, tea.Cmd) {
	if m.ultraSearchRegex != nil {
		m.clearUltraSearchState()
		return m, nil
	}
	if m.ultraStartup {
		if quit {
			m.cancelTaskOperations()
			m.invalidateTaskFlights()
			return m, tea.Quit
		}
		return m, nil
	}
	m.leaveUltraMode()
	return m, nil
}

func (m *Model) ultraPrepareSelectedTask() (int, bool) {
	id, err := m.getUltraSelectedTaskID()
	if err != nil {
		return 0, false
	}
	if !m.selectTaskByID(id) {
		return 0, false
	}

	m.ultraFocusedID = id
	return id, true
}

func (m *Model) handleUltraEditTask() (tea.Model, tea.Cmd) {
	if isJiraTask(m.getTaskForOpenURL()) {
		return m.handleEditTask()
	}
	if m.blockJiraAction("e") {
		return m, nil
	}
	id, ok := m.ultraPrepareSelectedTask()
	if !ok {
		return m, nil
	}

	return m, m.scheduleTaskEdit(id, m.taskAddressByID(id))
}

func (m *Model) handleUltraToggleStart() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("s") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleToggleStart()
}

func (m *Model) handleUltraMarkDone() (tea.Model, tea.Cmd) {
	if isJiraTask(m.getTaskForOpenURL()) {
		return m.handleMarkDone()
	}
	if m.blockJiraAction("d") {
		return m, nil
	}
	_, ok := m.ultraPrepareSelectedTask()
	if !ok {
		return m, nil
	}
	tsk, err := m.getSelectedTask()
	if err != nil {
		return m, nil
	}
	if tsk.Status == "completed" {
		m.statusMsg = "Task is already completed"
		return m, nil
	}
	return m, m.startBlink(tsk.ID, true)
}

func (m *Model) handleUltraDeleteTask() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("D") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleDeleteTask()
}

func (m *Model) handleUltraSetPriority() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("p") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleSetPriority()
}

func (m *Model) handleUltraSetDueDate() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("w") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleSetDueDate()
}

func (m *Model) handleUltraRemoveDueDate() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("W") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleRemoveDueDate()
}

func (m *Model) handleUltraEditTags() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("t") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleEditTags()
}

func (m *Model) handleUltraAnnotate(replace bool) (tea.Model, tea.Cmd) {
	key := "a"
	if replace {
		key = "A"
	}
	if m.blockJiraAction(key) {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleAnnotate(replace)
}

func (m *Model) handleUltraEditProject() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("J") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleEditProject()
}

func (m *Model) handleUltraSetRecurrence() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("R") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleSetRecurrence()
}

func (m *Model) handleUltraSetRecurringSeriesRecurrence() (tea.Model, tea.Cmd) {
	if m.blockJiraAction("ctrl+r") {
		return m, nil
	}
	if _, ok := m.ultraPrepareSelectedTask(); !ok {
		return m, nil
	}

	return m.handleSetRecurringSeriesRecurrence()
}
