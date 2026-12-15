package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.buetow.org/tasksamurai/internal"
	atable "git.buetow.org/tasksamurai/internal/atable"
	"git.buetow.org/tasksamurai/internal/debug"
	"git.buetow.org/tasksamurai/internal/task"
	uihelp "git.buetow.org/tasksamurai/internal/ui/help"
)

var priorityOptions = []string{"H", "M", "L", ""}

const taskOperationTimeout = 30 * time.Second

const maxColumnWidth = 15

var (
	urlRegex = regexp.MustCompile(`https?://\S+`)
	// fileRefRegex matches an @-prefixed file reference such as
	// "@path/to/file.txt". The leading (^|\s) anchor keeps it from matching
	// the "@host" part of an email address; capture group 2 is the path.
	fileRefRegex = regexp.MustCompile(`(^|\s)@(\S+)`)
	// fileRefSpacedRegex matches the "@ path/to/file.txt" form where a space
	// follows the @. Because "@ word" is extremely common in prose (e.g.
	// "meet @ 5pm"), a match here is only treated as a file reference when the
	// resolved path actually exists on disk; capture group 2 is the path.
	fileRefSpacedRegex = regexp.MustCompile(`(^|\s)@\s+(\S+)`)
	// youtubeHostRegex matches the host of a YouTube video link so the "o"
	// key can route it to an alternative browser. It covers youtube.com (with
	// optional www./m. subdomains) and the youtu.be short-link domain. Case is
	// ignored because hostnames are case-insensitive.
	youtubeHostRegex = regexp.MustCompile(`(?i)^(www\.|m\.)?(youtube\.com|youtu\.be)$`)
	searchRegexCache = make(map[string]*regexp.Regexp, 16)
	searchRegexMu    sync.RWMutex
)

type cellMatch struct {
	row int
	col int // display column index (position within activeColumns)
}

// Logical column indices. The display order is determined by activeColumns(),
// so these constants stay stable even when the compact view hides some of them.
const (
	colPri         = 0
	colID          = 1
	colAge         = 2
	colDue         = 3
	colRecur       = 4
	colProject     = 5
	colTags        = 6
	colAnnotations = 7
	colDescription = 8
	colUrgency     = 9
)

type undoRestore struct {
	uuid   string
	status string
}

type undoAction struct {
	label    string
	restores []undoRestore
}

// blinkState holds row-level blink animation state for the task table.
// A blink cycles the selected row's highlight on/off after a modification.
type blinkState struct {
	blinkID       int    // task ID currently being blinked (0 = none)
	blinkUUID     string // UUID of the blinked task; re-resolves blinkID after re-renders
	blinkRow      int    // row index in the table (-1 if not found)
	blinkOn       bool   // whether the highlight is currently inverted
	blinkCount    int    // number of blink cycles completed so far
	blinkMarkDone bool   // whether the row leaves the list when the blink ends
	blinkEnabled  bool   // when false, skip animation and complete immediately
	blinkGen      int    // generation of the live tick chain; older ticks are dropped
}

// autoRefreshState drives the periodic background reload of the task list.
// When autoRefresh is enabled the model reloads tasks every
// autoRefreshInterval, as if the user pressed "space". Reloads are skipped
// while any input/editing mode is active so user input is never clobbered.
type autoRefreshState struct {
	autoRefresh         bool          // whether periodic reload is enabled
	autoRefreshInterval time.Duration // delay between automatic reloads
	autoRefreshGen      int           // generation token; stale ticks are dropped
}

// searchState holds task-table and help-screen search state.
// Both search modes share this struct because only one is active at a time.
type searchState struct {
	searching     bool
	searchInput   textinput.Model
	searchRegex   *regexp.Regexp
	searchMatches []cellMatch
	searchIndex   int

	helpSearching     bool
	helpSearchInput   textinput.Model
	helpSearchRegex   *regexp.Regexp
	helpSearchMatches []int // line indices that match
	helpSearchIndex   int
}

// detailViewState holds all state for the task detail overlay.
// Blink fields here are separate from blinkState because they drive a
// per-field highlight inside the detail view rather than a table row.
type detailViewState struct {
	showTaskDetail              bool
	currentTaskDetailUUID       string
	currentTaskDetailFallbackID int
	detailSearching             bool
	detailSearchInput           textinput.Model
	detailSearchRegex           *regexp.Regexp
	detailFieldIndex            int  // currently selected field (-1 = none)
	detailBlinkField            int  // field currently blinking (-1 = none)
	detailBlinkOn               bool // whether the blink is currently on
	detailBlinkCount            int  // number of blink cycles completed so far
}

// detailScrollState holds the scrollable viewport for the task detail
// overlay so content taller than the screen stays reachable (pgup/pgdn,
// ctrl+u/ctrl+d; mouse-wheel msgs are also routed through Update, though
// mouse mode is not enabled app-wide). The viewport content is the rendered
// detail screen; field-highlight navigation (detailFieldIndex) is layered
// on top.
type detailScrollState struct {
	detailViewport viewport.Model
	// detailFieldLines maps field index -> first rendered line offset and
	// detailFieldEndLines to the section's last line; recomputed on every
	// detail render (render-time state sync).
	detailFieldLines    []int
	detailFieldEndLines []int
	// detailSearchMatchLine holds rendered line offsets matching the detail
	// search regex; detailSearchMatchIdx is the current n/N position.
	detailSearchMatchLine []int
	detailSearchMatchIdx  int
	// detailSearchFollow scrolls the first match into view right after the
	// user confirms a detail search with Enter.
	detailSearchFollow bool
	// detailFieldFollow re-scrolls detailFollowField into view on the next
	// render after content changed (reload re-render or blink start). It is
	// consumed in renderDetailScreen once the render has recomputed the line
	// offsets, so the scroll uses fresh geometry.
	detailFieldFollow bool
	detailFollowField int
	// detailFollowPrevLine/PrevEnd snapshot the followed field's line range
	// when a reload armed the follow. When the next render shows the range
	// unchanged (a no-op auto-refresh), the follow is skipped so reading a
	// scrolled detail view is never yanked back to the highlighted field.
	// Both set to -1 (blink starts) means follow unconditionally.
	detailFollowPrevLine int
	detailFollowPrevEnd  int
}

// ultraState holds the state for the ultra mode task list and its search UI.
type ultraState struct {
	showUltra        bool
	ultraCursor      int
	ultraOffset      int
	ultraSearching   bool
	ultraSearchInput textinput.Model
	ultraSearchRegex *regexp.Regexp
	ultraFiltered    []int
	ultraFocusedID   int
}

// detailEditState holds detail-overlay state that belongs to the external
// description editor flow instead of the overlay itself.
type detailEditState struct {
	detailDescEditing bool
}

// ultraModeState holds ultra-mode lifecycle flags that are separate from the
// cursor, search, and filter state.
type ultraModeState struct {
	ultraStartup bool
}

// helpState holds help-screen visibility and viewport state.
type helpState struct {
	showHelp     bool
	helpViewport viewport.Model
}

// shellState holds the Taskwarrior command prompt and captured output panel.
type shellState struct {
	shellActive         bool
	shellInput          textinput.Model
	shellHistory        []string
	shellOutputVisible  bool
	shellOutputTitle    string
	shellOutputViewport viewport.Model
	shellCompletion     task.CompletionSources
	shellCompletionLoad bool
}

// editState holds inline field-editing state for the task table.
// Each editing mode (annotate, desc, tags, …) is mutually exclusive;
// clearEditingModes resets them all before activating a new one.
type editState struct {
	worklog    jiraWorklogEditor
	annotating bool
	// annotateID keys blink targeting and detail-view highlighting; the
	// parallel annotateAddr is what mutations send to the task CLI (UUID
	// preferred, legacy numeric ID otherwise) so addressing survives
	// Taskwarrior's working-set renumbering. The same pairing applies to
	// every other field-editing mode below.
	annotateID         int
	annotateAddr       string
	annotateInput      textinput.Model
	replaceAnnotations bool

	descEditing bool
	descID      int
	descAddr    string
	descInput   textinput.Model

	tagsEditing bool
	tagsID      int
	tagsAddr    string
	tagsInput   textinput.Model

	dueEditing bool
	dueID      int
	dueAddr    string
	dueDate    time.Time

	recurEditing bool
	recurID      int
	recurAddr    string
	recurSeries  bool
	recurRoot    string
	recurInput   textinput.Model

	projEditing bool
	projID      int
	projAddr    string
	projInput   textinput.Model

	filterEditing bool
	filterInput   textinput.Model

	addingTask bool
	addInput   textinput.Model

	prioritySelecting bool
	priorityID        int
	priorityAddr      string
	priorityIndex     int

	editID int // task ID being edited in an external editor
}

// Model wraps a Bubble Tea table.Model to display tasks.
// Related fields are grouped into anonymous embedded sub-structs so that
// each concern can be reasoned about independently without changing the
// existing field-access syntax throughout the package.
type Model struct {
	tbl       atable.Model
	tblStyles atable.Styles

	blinkState        // row blink animation (see blinkState)
	autoRefreshState  // periodic background reload (see autoRefreshState)
	searchState       // task-table and help-screen search (see searchState)
	detailViewState   // task detail overlay (see detailViewState)
	detailScrollState // detail-overlay scroll viewport (see detailScrollState)
	ultraState        // ultra mode task list and search state (see ultraState)
	detailEditState   // detail-overlay external description editor state
	ultraModeState    // ultra-mode lifecycle flags
	helpState         // help-screen viewport state
	shellState        // Taskwarrior command prompt and output panel
	editState         // inline field editing (see editState)
	taskFlightState   // single-flight Taskwarrior gate (see taskFlightState)
	configEditState   // ctrl+e config editor and reload (see configedit.go)

	cellExpanded bool

	windowHeight int

	idWidth    int
	priWidth   int
	urgWidth   int
	dueWidth   int
	recurWidth int
	tagsWidth  int
	descWidth  int
	annWidth   int
	projWidth  int

	total      int
	inProgress int
	due        int
	completed  int // completed tasks currently shown (0 when the window is off)

	filters []string
	tasks   []task.Task
	twTasks []task.Task
	// incompleteUUIDs indexes the UUIDs of every not-yet-done task in
	// the loaded list; a task whose depends list names one of them is
	// blocked and renders in italics (see isBlockedTask).
	incompleteUUIDs map[string]bool
	// italicSupported reports whether the terminal advertises an italic
	// mode (terminfo sitm); blocked rows only render cursive when it does.
	italicSupported bool
	// ultraHeights caches rendered ultra card heights (ultraCardHeight).
	ultraHeights map[ultraHeightKey]int
	jira         jiraState

	// completedWindow is the completed-task display window toggled by the
	// V key: 0 hides completed tasks; 24h/4h/1h additionally show tasks
	// completed within that window before now.
	completedWindow time.Duration
	undoStack       []undoAction
	browserCmd      string
	// youtubeBrowserCmd, when non-empty, overrides browserCmd for YouTube
	// links opened with the "o" key. This lets the user route videos to a
	// browser better suited for them (e.g. chromium) while keeping the
	// default browser (e.g. firefox) for everything else.
	youtubeBrowserCmd string
	hotkeys           Hotkeys
	taskwarrior       task.Taskwarrior

	theme        Theme
	defaultTheme Theme
	disco        bool          // disco mode changes theme on every task modification
	compactView  bool          // compact view shows only Pri, Project, Description, Urg
	statusMsg    string        // temporary status message shown in status bar
	openPick     openPickState // "O" target list awaiting a digit (see openpick.go)

	taskContext       context.Context
	cancelTaskContext context.CancelFunc
}

var _ tea.Model = (*Model)(nil)

// editDoneMsg is emitted when the external editor process finishes.
type editDoneMsg struct{ err error }

// descEditDoneMsg is emitted when the external editor for description finishes.
type descEditDoneMsg struct {
	err      error
	tempFile string
}

type descEditLaunchMsg struct {
	tempFile string
}

type shellDoneMsg struct {
	result     task.RunResult
	err        error
	selectedID int
	gen        int
}

type shellCompletionMsg struct {
	sources task.CompletionSources
	gen     int
}

type openURLDoneMsg struct {
	err    error
	taskID int
}

// openFileDoneMsg is emitted when the foreground editor launched for an
// @path/to/file.txt reference (via the "o" key) finishes.
type openFileDoneMsg struct {
	err    error
	taskID int
}

// blinkMsg is one blink animation tick. gen identifies the tick chain that
// produced it: every newly started blink begins a fresh chain, and ticks of
// the chain it replaced are ignored so the animation never runs double speed.
type blinkMsg struct{ gen int }

// autoRefreshMsg is emitted by the auto-refresh timer to trigger a
// background reload of the task list. The gen field carries the generation
// token that was current when the tick was scheduled; a mismatch means the
// loop has been restarted (toggled off then on) and this tick is stale.
type autoRefreshMsg struct {
	gen int
}

type descriptionTempFile interface {
	Name() string
	WriteString(string) (int, error)
	Close() error
}

type reloadData struct {
	tasks          []task.Task
	ultraFilterIDs []int
	selectedUUID   string
	selectedID     int
}

func (m *Model) initTaskContext() {
	if m.taskContext != nil && m.cancelTaskContext != nil {
		return
	}
	m.taskContext, m.cancelTaskContext = context.WithCancel(context.Background())
}

func (m *Model) cancelTaskOperations() {
	m.jira.closed = true
	m.cancelJiraRequests()
	if m.cancelTaskContext != nil {
		m.cancelTaskContext()
	}
}

// cancelJiraRequests cancels every outstanding Jira request context without
// closing the Jira state, so a config reload can replace the state afterwards.
func (m *Model) cancelJiraRequests() {
	if m.jira.cancel != nil {
		m.jira.cancel()
	}
	if m.jira.filtersCancel != nil {
		m.jira.filtersCancel()
	}
	if m.jira.detailCancel != nil {
		m.jira.detailCancel()
	}
	if m.jira.commentCancel != nil {
		m.jira.commentCancel()
	}
	if m.jira.mutationCancel != nil {
		m.jira.mutationCancel()
	}
}

func (m *Model) taskOperationContext() (context.Context, context.CancelFunc) {
	m.initTaskContext()
	return context.WithTimeout(m.taskContext, taskOperationTimeout)
}

// blinkInterval controls how quickly the row flashes when a task changes.
// A shorter interval results in a faster blink. 112.5ms blinks a third faster
// than the previous 150ms (150ms * 3/4).
const blinkInterval = 112500 * time.Microsecond

// blinkCycles is the number of times to blink before stopping.
// The total blink duration is blinkInterval * blinkCycles.
const blinkCycles = 8

// autoRefreshDefaultInterval is the defensive fallback for auto-refresh
// paths that encounter an unset interval; handleCycleAutoRefresh always
// writes a concrete interval from the Z-key cycle when enabling.
const autoRefreshDefaultInterval = 10 * time.Second

func prepareDescriptionTempFile(description string, newTempFile func() (descriptionTempFile, error)) (string, error) {
	tmpFile, err := newTempFile()
	if err != nil {
		return "", err
	}

	tmpPath := tmpFile.Name()

	_, writeErr := tmpFile.WriteString(description)
	closeErr := tmpFile.Close()
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return "", writeErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}

	return tmpPath, nil
}

// editCmd returns a command that edits the task and sends an
// editDoneMsg once the process is complete. addr is the task's CLI address
// (taskAddress) — the UUID, so the editor opens the intended task even if
// Taskwarrior renumbered IDs since the in-memory list was loaded.
func (m *Model) editCmd(addr string) tea.Cmd {
	// Guarded here as well as in scheduleTaskEdit: this is the boundary that
	// actually starts task(1), and a Jira key must never reach it.
	if strings.HasPrefix(addr, "jira:") {
		m.statusMsg = "Jira summaries use the inline editor"
		return nil
	}
	c := m.taskwarriorClient().EditCmd(addr)
	return tea.ExecProcess(c, func(err error) tea.Msg { return editDoneMsg{err: err} })
}

// editDescriptionCmd returns a command that prepares the description temp file.
func editDescriptionCmd(description string) tea.Cmd {
	return func() tea.Msg {
		tmpPath, err := prepareDescriptionTempFile(description, func() (descriptionTempFile, error) {
			return os.CreateTemp("", "tasksamurai-desc-*.txt")
		})
		if err != nil {
			return descEditDoneMsg{err: err, tempFile: ""}
		}

		return descEditLaunchMsg{tempFile: tmpPath}
	}
}

func launchDescriptionEditorCmd(tmpPath string) tea.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	c := exec.Command(editor, tmpPath)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr

	return tea.ExecProcess(c, func(err error) tea.Msg {
		return descEditDoneMsg{err: err, tempFile: tmpPath}
	})
}

func blinkCmd(gen int) tea.Cmd {
	return tea.Tick(blinkInterval, func(time.Time) tea.Msg { return blinkMsg{gen: gen} })
}

// newBlinkTick starts a fresh tick chain, retiring the previous one.
func (m *Model) newBlinkTick() tea.Cmd {
	m.blinkGen++
	return blinkCmd(m.blinkGen)
}

// autoRefreshCmd schedules the next auto-refresh tick after the configured
// interval. The gen token is echoed back in the resulting autoRefreshMsg so
// stale ticks from a previous loop incarnation can be ignored. Returning it
// from Update keeps the reload loop alive.
func autoRefreshCmd(interval time.Duration, gen int) tea.Cmd {
	return tea.Tick(interval, func(time.Time) tea.Msg { return autoRefreshMsg{gen: gen} })
}

func (m *Model) taskwarriorClient() task.Taskwarrior {
	if isNilTaskwarrior(m.taskwarrior) {
		panic("ui.Model Taskwarrior client is nil; use ui.New or ui.NewWithTaskwarrior")
	}
	return m.taskwarrior
}

func isNilTaskwarrior(tw task.Taskwarrior) bool {
	if tw == nil {
		return true
	}

	value := reflect.ValueOf(tw)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// clearEditingModes ensures only one editing mode is active at a time
func (m *Model) clearEditingModes() {
	m.worklog.editing = false
	m.worklog.input.Blur()
	m.annotating = false
	m.descEditing = false
	m.tagsEditing = false
	m.dueEditing = false
	m.recurEditing = false
	m.recurSeries = false
	m.recurRoot = ""
	m.projEditing = false
	m.filterEditing = false
	m.addingTask = false
	m.searching = false
	m.shellActive = false
	m.prioritySelecting = false
}

// startDetailBlink starts blinking a field in the detail view
func (m *Model) startDetailBlink(fieldIndex int) tea.Cmd {
	if !m.showTaskDetail {
		return nil
	}
	if m.disco {
		m.theme = RandomTheme()
		m.applyTheme()
	}
	m.detailBlinkField = fieldIndex
	m.detailBlinkOn = true
	// Counts up to blinkCycles as ticks arrive. Seeding it with blinkCycles
	// made the very first tick hit the stop condition, so the field flashed
	// once instead of blinking for blinkInterval * blinkCycles.
	m.detailBlinkCount = 0
	// Defer scroll-into-view to the next render: the content may have just
	// changed (blink starts from DoneMsg handlers), so the scroll must use
	// the freshly recomputed line offsets. Blink feedback is always shown:
	// arm an unconditional follow.
	m.detailFieldFollow = true
	m.detailFollowField = fieldIndex
	m.detailFollowPrevLine = -1
	m.detailFollowPrevEnd = -1
	return m.newBlinkTick()
}

// finishBlinkImmediately ends a blink that will never be animated: either
// blinking is disabled, or the task has no row in the current table to flash.
// A done blink takes its row off the list right away.
func (m *Model) finishBlinkImmediately() {
	uuid, markDone := m.blinkUUID, m.blinkMarkDone
	m.clearRowBlink()
	if markDone {
		m.applyLocalDone(uuid)
	}
}

// endRowBlink finishes a running row blink early, as if its last tick had
// arrived. A new blink calls it so the previous row is not left highlighted
// and a done row still leaves the list.
func (m *Model) endRowBlink() {
	if m.blinkID == 0 {
		return
	}
	m.blinkOn = false
	m.updateBlinkRow()
	m.finishBlinkImmediately()
}

// reconcileRowBlink re-resolves the blinking row after the task list was
// replaced (an applied export or a local patch). The blink is purely visual
// and no longer blocks keys, so the list can change under it: the numeric ID
// may now belong to another task, and only the UUID still names the row.
func (m *Model) reconcileRowBlink() {
	if m.blinkID == 0 {
		return
	}
	if m.blinkUUID == "" {
		m.blinkRow = m.taskIndexByID(m.blinkID)
		return
	}
	for i := range m.tasks {
		if m.tasks[i].UUID == m.blinkUUID {
			m.blinkID, m.blinkRow = m.tasks[i].ID, i
			return
		}
	}
	// The row is gone (done confirmed, deleted, filtered out).
	m.clearRowBlink()
}

// submitDone submits the Taskwarrior done job for the task with id. It
// reports false when the job was not accepted.
func (m *Model) submitDone(id int) (tea.Cmd, bool) {
	addr := m.taskAddressByID(id)
	if addr == "" {
		addr = strconv.Itoa(id)
	}
	meta := mutateMeta{undo: m.doneUndoForID(id), addr: addr}
	return m.submitMutation("Marking done…", meta, doneOp(addr))
}

// startBlink flashes the row of task id as visual confirmation. With
// markDone it also submits the done job right away and removes the row when
// the animation ends, so the list reacts at once while Taskwarrior writes in
// the background. The blink never blocks keys; starting another one simply
// finishes the current one early.
func (m *Model) startBlink(id int, markDone bool) tea.Cmd {
	var doneCmd tea.Cmd
	if markDone {
		if t := m.taskByID(id); isJiraTask(t) {
			return m.scheduleJiraTransition(t, "done")
		}
		if m.blockJiraAddress(m.taskAddressByID(id), "d") {
			return nil
		}
		var ok bool
		if doneCmd, ok = m.submitDone(id); !ok {
			return nil
		}
	}
	m.endRowBlink()
	m.blinkRow = m.taskIndexByID(id)
	m.blinkID = id
	m.blinkUUID = ""
	if m.blinkRow >= 0 {
		m.blinkUUID = m.tasks[m.blinkRow].UUID
	}
	m.blinkMarkDone = markDone

	if !m.blinkEnabled || m.blinkRow == -1 {
		// Nothing to animate. A task can be outside the current table when
		// an edit pushed it out of the active filter (a due date moved past
		// the filter window, a new wait date).
		m.finishBlinkImmediately()
		return doneCmd
	}
	if m.disco {
		m.theme = RandomTheme()
		m.applyTheme()
	}
	m.blinkOn = true
	m.blinkCount = 0
	m.updateBlinkRow()
	return tea.Batch(doneCmd, m.newBlinkTick())
}

// New creates a new UI model with the provided rows.
func New(filters []string, browserCmd string, options ...ModelOption) (Model, error) {
	return NewWithTaskwarrior(filters, browserCmd, task.NewTaskwarrior(), options...)
}

// NewWithTaskwarrior creates a UI model using the provided Taskwarrior client.
func NewWithTaskwarrior(filters []string, browserCmd string, tw task.Taskwarrior, options ...ModelOption) (Model, error) {
	if isNilTaskwarrior(tw) {
		return Model{}, errors.New("taskwarrior client is nil")
	}
	m := Model{filters: filters, browserCmd: browserCmd, taskwarrior: tw, blinkState: blinkState{blinkEnabled: true}, italicSupported: detectItalicSupport()}
	m.initTaskContext()
	for _, option := range options {
		if option != nil {
			if err := option(&m); err != nil {
				m.cancelTaskOperations()
				return Model{}, err
			}
		}
	}
	m.annotateInput = textinput.New()
	m.annotateInput.Prompt = "annotation: "
	m.descInput = textinput.New()
	m.descInput.Prompt = "description: "
	m.tagsInput = textinput.New()
	m.tagsInput.Prompt = "tags: "
	m.recurInput = textinput.New()
	m.recurInput.Prompt = "recur: "
	m.projInput = textinput.New()
	m.projInput.Prompt = "project: "
	m.dueDate = time.Now()
	m.searchInput = textinput.New()
	m.searchInput.Prompt = "search: "
	m.helpSearchInput = textinput.New()
	m.helpSearchInput.Prompt = "help search: "
	m.ultraSearchInput = textinput.New()
	m.ultraSearchInput.Prompt = "ultra search: "
	m.filterInput = textinput.New()
	m.filterInput.Prompt = "filter: "

	m.addInput = textinput.New()
	m.addInput.Prompt = "add: "
	m.shellInput = textinput.New()
	m.shellInput.Prompt = "task "

	m.defaultTheme = DefaultTheme()
	m.theme = m.defaultTheme

	if m.initialLoadPending {
		// Deferred load (WithDeferredLoad): start with an empty table so the
		// TUI can draw at once; Init schedules the first export.
		data := reloadData{}
		m.processTasks(&data)
		m.renderTasks(data)
		m.wantReload(reloadMeta{})
		return m, nil
	}
	if err := m.reload(); err != nil {
		m.cancelTaskOperations()
		return Model{}, err
	}

	return m, nil
}

// WithDeferredLoad makes the constructor return before the first export has
// run. A slow `task export` (large database, sync, hooks) then no longer
// delays the first frame: the TUI opens with "Loading tasks…" and fills in
// when Taskwarrior answers. A failing export is reported in the status line
// (space retries) instead of preventing startup.
func WithDeferredLoad() ModelOption {
	return func(m *Model) error {
		m.initialLoadPending = true
		return nil
	}
}

func (m *Model) newTable(rows []atable.Row) (atable.Model, atable.Styles) {
	cols := m.buildColumns()
	t := atable.New(
		atable.WithColumns(cols),
		atable.WithRows(rows),
		atable.WithFocused(true),
		atable.WithShowHeaders(false),
	)
	styles := atable.DefaultStyles()
	styles.Cell = styles.Cell.Padding(0, 1)
	t.SetStyles(styles)
	m.tbl = t
	m.tblStyles = styles
	m.applyTheme()
	return m.tbl, m.tblStyles
}

func (m *Model) reload() error {
	data, err := m.fetchTasks()
	if err != nil {
		return err
	}

	m.processTasks(&data)
	m.renderTasks(data)
	return nil
}

func (m *Model) fetchTasks() (reloadData, error) {
	ctx, cancel := m.taskOperationContext()
	defer cancel()
	return exportReloadData(ctx, m.taskwarriorClient(), m.captureReloadSnapshot())
}

func (m *Model) processTasks(data *reloadData) {
	if m.jira.source != nil {
		if selected := m.getTaskForOpenURL(); selected != nil {
			data.selectedUUID, data.selectedID = selected.UUID, selected.ID
		}
	}
	data.tasks = m.mergeJiraRows(data.tasks)
	m.tasks = data.tasks
	m.incompleteUUIDs = incompleteDependencyUUIDs(m.tasks)
	m.ultraHeights = nil
	assignCompletedDisplayIDs(m.tasks)
	m.reconcileRowBlink()
	m.total = m.taskwarriorClient().TotalTasks(data.tasks)
	m.inProgress = m.taskwarriorClient().InProgressTasks(data.tasks)
	m.due = m.taskwarriorClient().DueTasks(data.tasks, time.Now())
	m.completed = m.taskwarriorClient().CompletedTasks(data.tasks)

	if m.showTaskDetail {
		m.refreshCurrentTaskDetail()
		// The re-rendered detail content may shift lines (e.g. an edited
		// description changed length); re-scroll the highlighted field into
		// view at the next render, using fresh geometry. Snapshot the field's
		// current line range: an unchanged range (periodic auto-refresh with
		// identical data) must not yank a manually scrolled view back.
		m.detailFieldFollow = true
		m.detailFollowField = m.detailFieldIndex
		m.detailFollowPrevLine = detailFieldLine(m.detailFieldLines, m.detailFieldIndex)
		m.detailFollowPrevEnd = detailFieldLine(m.detailFieldEndLines, m.detailFieldIndex)
	}

	m.computeColumnWidths()

	if m.ultraSearchRegex != nil {
		m.ultraFiltered = m.ultraFilteredIndexes(m.ultraSearchRegex)
	} else {
		m.rebuildUltraFiltered(data.ultraFilterIDs)
	}
}

// assignCompletedDisplayIDs gives every completed task a negative display ID.
// Taskwarrior exports completed tasks with ID 0 (they are outside the pending
// working set), which would break the ID-based selection, blink, and ultra-mode
// flows. Negative IDs never collide with real pending IDs and never reach the
// task CLI: all mutations address completed tasks by UUID via taskAddress.
// The IDs are assigned in list order (most recently completed first), so they
// stay stable until a new completion renumbers older rows; ID-keyed selection
// restore may then land on a different completed row, which is acceptable
// because every mutating flow (delete, undo, detail) is UUID-keyed.
func assignCompletedDisplayIDs(tasks []task.Task) {
	next := -1
	for i := range tasks {
		if tasks[i].Status == "completed" && tasks[i].ID == 0 {
			tasks[i].ID = next
			next--
		}
	}
}

// incompleteDependencyUUIDs indexes the UUIDs of every task in tasks that is
// not done yet (pending, waiting, recurring). A task depending on one of
// them is blocked; completed and deleted dependencies never block.
func incompleteDependencyUUIDs(tasks []task.Task) map[string]bool {
	var pendingUUIDs map[string]bool
	for _, t := range tasks {
		if t.Status == "completed" || t.Status == "deleted" {
			continue
		}
		if pendingUUIDs == nil {
			pendingUUIDs = make(map[string]bool, len(tasks))
		}
		pendingUUIDs[t.UUID] = true
	}
	return pendingUUIDs
}

// isBlockedTask reports whether t depends on another task in the loaded list
// that is not done yet. Dependencies outside the loaded list (filtered out, or
// completed while the completed window hides them) never block a row, so the
// indicator can only clear, never stick, as work finishes.
func (m *Model) isBlockedTask(t task.Task) bool {
	if len(t.Depends) == 0 || t.Status == "completed" || t.Status == "deleted" {
		return false
	}
	for _, dep := range t.Depends {
		if m.incompleteUUIDs[dep] {
			return true
		}
	}
	return false
}

func (m *Model) renderTasks(data reloadData) {
	rows := m.buildTaskRows(data.tasks)
	if m.tbl.Columns() == nil {
		m.tbl, m.tblStyles = m.newTable(rows)
	} else {
		m.tbl.SetRows(rows)
	}
	if m.jira.source != nil {
		// Source changes can hide the selected row; keep the fallback in range.
		m.tbl.SetCursor(m.tbl.Cursor())
		for i, t := range m.tasks {
			if (data.selectedUUID != "" && t.UUID == data.selectedUUID) || (data.selectedUUID == "" && data.selectedID != 0 && t.ID == data.selectedID) {
				m.tbl.SetCursor(i)
				if m.showUltra && m.ultraFocusedID == 0 {
					m.ultraFocusedID = t.ID
				}
				break
			}
		}
	}
	m.reconcileUltraSelection()
	m.updateSelectionHighlight(-1, m.tbl.Cursor(), 0, m.tbl.ColumnCursor())
}

func (m *Model) buildTaskRows(tasks []task.Task) []atable.Row {
	rows := make([]atable.Row, 0, len(tasks))
	m.searchMatches = nil
	for i, tsk := range tasks {
		rows = append(rows, m.taskToRowSearch(tsk, m.searchRegex, m.tblStyles, -1))
		if m.searchRegex == nil {
			continue
		}
		if tsk.IDText != "" && m.searchRegex.MatchString(tsk.IDText) {
			if c := m.logicalToDisplay(colID); c >= 0 {
				m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
			}
		}
		if m.searchRegex.MatchString(taskDisplayRecur(tsk)) {
			if c := m.logicalToDisplay(colRecur); c >= 0 {
				m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
			}
		}
		if m.searchRegex.MatchString(taskDisplayProject(tsk)) {
			if c := m.logicalToDisplay(colProject); c >= 0 {
				m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
			}
		}
		tags := strings.Join(taskDisplayTags(tsk), " ")
		if m.searchRegex.MatchString(tags) {
			if c := m.logicalToDisplay(colTags); c >= 0 {
				m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
			}
		}
		if m.searchRegex.MatchString(tsk.Description) {
			if c := m.logicalToDisplay(colDescription); c >= 0 {
				m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
			}
		}
		if isJiraTask(&tsk) {
			if m.searchRegex.MatchString(formatWorkTime(tsk.JiraTimeSpent)) {
				if c := m.logicalToDisplay(colAnnotations); c >= 0 {
					m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
				}
			}
			continue
		}
		for _, a := range tsk.Annotations {
			if m.searchRegex.MatchString(a.Description) {
				if c := m.logicalToDisplay(colAnnotations); c >= 0 {
					m.searchMatches = append(m.searchMatches, cellMatch{row: i, col: c})
				}
				break
			}
		}
	}
	if len(m.searchMatches) > 0 {
		m.searchIndex = 0
	}
	return rows
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	// With a deferred load the first export is owed from the constructor.
	first := m.startWantedReload()
	if first != nil && m.initialLoadPending {
		m.statusMsg = "Loading tasks…"
	}
	return tea.Batch(first, m.scheduleJiraReload(false))
}

// update is the message dispatcher behind Update (queuedactions.go), which
// wraps it to replay task actions queued while a flight was busy.
func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case jiraMutationDoneMsg:
		return m.handleJiraMutationDone(msg)
	case jiraDetailDoneMsg:
		return m.handleJiraDetailDone(msg)
	case jiraCommentDoneMsg:
		return m.handleJiraCommentDone(msg)
	case jiraFiltersDoneMsg:
		return m.handleJiraFiltersDone(msg)
	case jiraReloadDoneMsg:
		return m.handleJiraReloadDone(msg)
	case debug.DumpStateMsg:
		// Handled unconditionally, ahead of every mode check below, so a
		// SIGUSR1 dump still works even if a stuck mode flag is exactly
		// what's swallowing every other keypress.
		return m.dumpState()
	case tea.WindowSizeMsg:
		// Handle resize in all modes, including during input
		return m.handleWindowResize(msg)
	case editDoneMsg:
		return m.handleEditDone(msg)
	case descEditLaunchMsg:
		return m, launchDescriptionEditorCmd(msg.tempFile)
	case descEditDoneMsg:
		return m.handleDescEditDone(msg)
	case shellDoneMsg:
		return m.handleShellDone(msg)
	case taskReloadDoneMsg:
		return m.handleTaskReloadDone(msg)
	case mutateDoneMsg:
		return m.handleMutateDone(msg)
	case deleteSeriesDoneMsg:
		return m.handleDeleteSeriesDone(msg)
	case undoActionDoneMsg:
		return m.handleUndoActionDone(msg)
	case shellEditLaunchMsg:
		if msg.err != nil {
			m.showError(fmt.Errorf("preparing editor: %w", msg.err))
			return m, nil
		}
		return m, launchShellEditorCmd(msg.tempFile)
	case shellEditDoneMsg:
		return m.handleShellEditDone(msg)
	case configEditLaunchMsg:
		return m.handleConfigEditLaunch(msg)
	case configEditDoneMsg:
		return m.handleConfigEditDone(msg)
	case configReloadDoneMsg:
		return m.handleConfigReloadDone(msg)
	case shellCompletionMsg:
		return m.handleShellCompletion(msg)
	case openURLDoneMsg:
		return m.handleOpenURLDone(msg)
	case openFileDoneMsg:
		return m.handleOpenFileDone(msg)
	case blinkMsg:
		return m.handleBlinkMsg(msg)
	case autoRefreshMsg:
		return m.handleAutoRefresh(msg)
	case clearStatusMsg:
		m.statusMsg = ""
		return m, nil
	case tea.KeyPressMsg:
		if m.worklog.editing {
			return m.handleJiraWorklogInput(msg)
		}
		if m.jira.picker.open {
			return m.handleJiraFilterPickerKey(msg)
		}
		if !m.anyInputActive() && !m.showHelp && m.blockJiraAction(msg.String()) {
			return m, nil
		}
		// No key is ever held back for Taskwarrior: a blink is only visual
		// and writers queue behind the gate (queuedactions.go), so every
		// press is handled right away whatever task(1) is doing.
		if m.quitWhenDrained && msg.String() != "q" && msg.String() != "Q" {
			// Any other key means the user carries on working.
			m.quitWhenDrained = false
			m.statusMsg = "Quit cancelled"
		}
		if handled, model, cmd := m.handleOverlayKey(msg); handled {
			return model, cmd
		}

		// Check if we're in detail view
		if m.showTaskDetail {
			// If we're editing in detail view, let editing modes handle it
			if m.annotating || m.descEditing || m.prioritySelecting || m.tagsEditing || m.dueEditing || m.recurEditing || m.projEditing {
				if handled, model, cmd := m.handleEditingModes(msg); handled {
					return model, cmd
				}
			}
			// Otherwise handle detail view navigation
			return m.handleTaskDetailMode(msg)
		}

		if m.showHelp {
			if handled, model, cmd := m.handleEditingModes(msg); handled {
				return model, cmd
			}
			return m.handleNormalMode(msg)
		}

		if m.showUltra {
			if m.ultraSearching {
				return m.handleUltraSearchMode(msg)
			}
			if handled, model, cmd := m.handleEditingModes(msg); handled {
				return model, cmd
			}
			return m.handleUltraMode(msg)
		}

		// Check if we're in any editing mode
		if handled, model, cmd := m.handleEditingModes(msg); handled {
			return model, cmd
		}

		// Otherwise handle normal mode
		return m.handleNormalMode(msg)
	}

	if m.worklog.editing {
		var cmd tea.Cmd
		m.worklog.input, cmd = m.worklog.input.Update(msg)
		return m, cmd
	}

	// Default case - pass through to appropriate component
	if m.showTaskDetail {
		// Update detail viewport for mouse wheel and other events
		var cmd tea.Cmd
		m.detailViewport, cmd = m.detailViewport.Update(msg)
		return m, cmd
	}
	if m.showHelp {
		// Update help viewport for mouse wheel and other events
		var cmd tea.Cmd
		m.helpViewport, cmd = m.helpViewport.Update(msg)
		return m, cmd
	}

	var cmd tea.Cmd
	m.tbl, cmd = m.tbl.Update(msg)
	return m, cmd
}

// handleWindowResize handles window resize events
func (m *Model) handleWindowResize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.tbl.SetWidth(msg.Width)
	m.windowHeight = msg.Height
	m.shellInput.SetWidth(msg.Width)
	m.computeColumnWidths()
	m.updateTableHeight()
	if m.showUltra {
		if m.ultraSearchRegex != nil {
			m.ultraFiltered = m.ultraFilteredIndexes(m.ultraSearchRegex)
		}
		m.ultraEnsureVisible()
		m.syncUltraTableSelection()
	}

	// Update detail viewport on resize so the scrollable detail overlay
	// always fills the current window.
	if m.showTaskDetail && m.detailViewport.Width() > 0 {
		width, height := m.detailViewSize()
		if width > 0 && height > 0 {
			m.detailViewport.SetWidth(width)
			m.detailViewport.SetHeight(height)
		}
	}

	// Update help viewport if active
	if m.showHelp && m.helpViewport.Width() > 0 {
		width := msg.Width - 4
		height := msg.Height - 6
		if width > 0 && height > 0 {
			m.helpViewport.SetWidth(width)
			m.helpViewport.SetHeight(height)
		}
	}
	if m.shellOutputVisible {
		height := msg.Height - 2
		if height < 1 {
			height = 1
		}
		m.shellOutputViewport.SetWidth(msg.Width)
		m.shellOutputViewport.SetHeight(height)
	}

	return m, nil
}

// handleBlinkMsg advances every blink animation that is currently running.
//
// The detail-view field blink and the table row blink share one tick chain,
// so both must be advanced on every tick and a new tick scheduled while
// either is still going. Ticks from a chain that a newer blink replaced are
// dropped (see blinkMsg).
func (m *Model) handleBlinkMsg(msg blinkMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.blinkGen {
		return m, nil
	}
	detailBlinking := m.advanceDetailBlink()
	m.advanceRowBlink()
	if detailBlinking || m.blinkID != 0 {
		return m, blinkCmd(m.blinkGen)
	}
	return m, nil
}

// advanceDetailBlink toggles the detail-view field highlight for this tick
// and reports whether the animation needs further ticks.
func (m *Model) advanceDetailBlink() bool {
	if !m.showTaskDetail || m.detailBlinkField == -1 {
		return false
	}

	m.detailBlinkOn = !m.detailBlinkOn
	m.detailBlinkCount++
	if m.detailBlinkCount < blinkCycles {
		return true
	}

	m.detailBlinkField = -1
	m.detailBlinkOn = false
	m.detailBlinkCount = 0
	return false
}

// advanceRowBlink toggles the table row highlight for this tick. On the last
// tick the highlight is removed and, for a done blink, the row leaves the
// list (the done job itself was submitted when the blink started).
func (m *Model) advanceRowBlink() {
	if m.blinkID == 0 {
		return
	}
	m.blinkOn = !m.blinkOn
	m.blinkCount++
	if m.blinkCount < blinkCycles {
		m.updateBlinkRow()
		return
	}
	m.endRowBlink()
}

// clearRowBlink resets all table-row blink state.
func (m *Model) clearRowBlink() {
	m.blinkID = 0
	m.blinkUUID = ""
	m.blinkRow = -1
	m.blinkOn = false
	m.blinkCount = 0
	m.blinkMarkDone = false
}

// anyInputActive reports whether the user is currently entering text or
// navigating an overlay (annotate, filter, search, shell prompt, detail
// search, ultra search, or any inline field editor). Auto-refresh reloads
// are skipped while this is true so the reload never clobbers user input.
func (m *Model) anyInputActive() bool {
	return m.worklog.editing || m.annotating || m.descEditing || m.tagsEditing || m.dueEditing ||
		m.recurEditing || m.projEditing || m.filterEditing || m.jira.picker.open || m.addingTask ||
		m.prioritySelecting || m.searching || m.shellActive ||
		m.shellOutputVisible || m.detailSearching || m.ultraSearching ||
		m.detailDescEditing || m.editID != 0 || m.openPick.active()
}

// handleAutoRefresh reloads the task list on the periodic auto-refresh tick
// and reschedules the next tick. The reload is skipped (but the loop kept
// alive) while the user is editing so input is never disrupted. Stale ticks
// from a previous loop incarnation (after an off/on toggle) are dropped via
// the generation token so duplicate loops cannot accumulate. Toggling
// auto-refresh off stops the loop by not rescheduling.
func (m *Model) handleAutoRefresh(msg autoRefreshMsg) (tea.Model, tea.Cmd) {
	if !m.autoRefresh || msg.gen != m.autoRefreshGen {
		return m, nil
	}
	interval := m.autoRefreshInterval
	if interval <= 0 {
		interval = autoRefreshDefaultInterval
	}
	// The next tick is always scheduled here, independent of the reload:
	// a reload can be cancelled by a writer and re-run later, and tying the
	// loop to its completion would let that silently end auto-refresh.
	tick := autoRefreshCmd(interval, m.autoRefreshGen)
	// Skip while the user is typing, while any Taskwarrior flight is active
	// or while writes are still queued (their own reload follows anyway).
	// Do not use shellActive: it is cleared before shellRunCmd returns, so
	// it is false while the shell task is still running; taskFlight covers that.
	if !m.anyInputActive() && !m.taskFlightActive() && m.unwrittenChanges() == 0 {
		if cmd := m.scheduleTaskReload(reloadMeta{reason: reloadReasonAuto}); cmd != nil {
			return m, tea.Batch(cmd, m.scheduleJiraReload(false), m.scheduleJiraFilters(false), tick)
		}
	}
	return m, tick
}

// View renders the table UI.
func (m *Model) View() tea.View {
	var content string
	switch {
	case m.showHelp:
		m.updateHelpContent()
		content = m.renderHelpScreen()
	case m.showTaskDetail:
		content = m.renderDetailScreen()
	case m.shellOutputVisible:
		content = m.renderShellOutputScreen()
	case m.showUltra:
		content = m.renderUltraScreen()
	default:
		content = m.renderTableScreen()
	}

	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

// appendInlineInputOverlay appends whichever active inline-editing widget
// (annotate, due, priority, desc, tags, recur, project, filter, add, search)
// should be displayed below the table. At most one is active at a time.
func (m *Model) appendInlineInputOverlay(view string) string {
	var overlay string
	switch {
	case m.jira.picker.open:
		overlay = m.jiraFilterPickerView()
	case m.worklog.editing:
		overlay = m.worklog.input.View()
	case m.annotating:
		overlay = m.annotateInput.View()
	case m.dueEditing:
		overlay = m.dueView(true)
	case m.prioritySelecting:
		overlay = m.priorityView(true)
	case m.descEditing:
		overlay = m.descInput.View()
	case m.tagsEditing:
		overlay = m.tagsInput.View()
	case m.recurEditing:
		overlay = m.recurInput.View()
	case m.projEditing:
		overlay = m.projInput.View()
	case m.filterEditing:
		overlay = m.filterInput.View()
	case m.addingTask:
		overlay = m.addInput.View()
	case m.searching:
		overlay = m.searchInput.View()
	case m.shellActive:
		overlay = m.shellInput.View()
	}

	if overlay != "" {
		view = lipgloss.JoinVertical(lipgloss.Left, view, overlay)
	}
	return view
}

func (m *Model) renderUltraScreen() string {
	return m.renderUltraModus()
}

func (m *Model) renderTableScreen() string {
	// expandedCellView is only appended when the user has toggled the
	// expanded-cell panel open; including it unconditionally caused a
	// double-render whenever cellExpanded was true.
	view := lipgloss.JoinVertical(lipgloss.Left,
		m.topStatusLine(),
		m.tbl.View(),
		m.statusLine(),
	)
	if m.cellExpanded {
		view = lipgloss.JoinVertical(lipgloss.Left, view, m.expandedCellView())
	}
	return m.appendInlineInputOverlay(view)
}

// updateHelpContent updates the help viewport content
func (m *Model) updateHelpContent() {
	m.helpViewport.SetContent(m.activeHelpContent())
}

// buildHelpContent builds the help content
func (m *Model) buildHelpContent() string {
	return uihelp.Render(m.helpSections(), m.helpPalette(), m.helpSearchRegex)
}

// renderHelpScreen renders the help screen with optional search highlighting
func (m *Model) renderHelpScreen() string {
	containerStyle := lipgloss.NewStyle().
		Padding(1, 2)

	// Render viewport
	viewportView := m.helpViewport.View()

	result := containerStyle.Render(viewportView)

	// Add search input at the bottom if in help search mode
	if m.helpSearching {
		searchStyle := lipgloss.NewStyle().
			Padding(0, 2)
		result = lipgloss.JoinVertical(lipgloss.Left,
			result,
			searchStyle.Render(m.helpSearchInput.View()),
		)
	}

	return result
}

// getHelpLines returns searchable help content as plain text lines
func (m *Model) getHelpLines() []string {
	return uihelp.Lines(m.activeHelpSections())
}

func (m *Model) activeHelpContent() string {
	if m.showUltra {
		return m.buildUltraHelpContent()
	}
	return m.buildHelpContent()
}

func (m *Model) activeHelpSections() []uihelp.Section {
	if m.showUltra {
		return m.ultraHelpSections()
	}
	return m.helpSections()
}

func (m *Model) helpPalette() uihelp.Palette {
	return uihelp.Palette{
		HeaderFG: m.theme.HeaderFG,
		HeaderBG: m.theme.SelectedBG,
		KeyFG:    m.theme.SelectedFG,
		DescFG:   "250",
		SearchFG: m.theme.SearchFG,
		SearchBG: m.theme.SearchBG,
	}
}

func (m *Model) helpSections() []uihelp.Section {
	return []uihelp.Section{
		{
			Title: "Navigation",
			Items: []uihelp.Item{
				{Key: "↑/k, ↓/j", Desc: "move up/down"},
				{Key: "←/h, →/l", Desc: "move left/right"},
				{Key: m.configuredHotkeys().First + ", g, Home", Desc: "go to start"},
				{Key: "G, End", Desc: "go to end"},
				{Key: "pgup/pgdn, b", Desc: "page up/down"},
				{Key: "ctrl+u/ctrl+d", Desc: "half page up/down"},
				{Key: m.configuredHotkeys().Random, Desc: "jump to random task"},
				{Key: m.configuredHotkeys().RandomNoDue, Desc: "jump to random task (no due date)"},
			},
		},
		{
			Title: "Task Management",
			Items: []uihelp.Item{
				{Key: "Enter", Desc: "view task details"},
				{Key: "+", Desc: "add new task"},
				{Key: "e, E", Desc: "edit entire task"},
				{Key: "d", Desc: "mark task done"},
				{Key: "D", Desc: "delete task/recurring series"},
				{Key: "U", Desc: "undo last done/delete"},
				{Key: "s", Desc: "start/stop task"},
				{Key: "ctrl+w", Desc: "log work on Jira issue"},
			},
		},
		{
			Title: "Task Fields",
			Items: []uihelp.Item{
				{Key: "i", Desc: "edit current field"},
				{Key: "p", Desc: "set priority"},
				{Key: "w, W", Desc: "set/remove due date"},
				{Key: "r", Desc: "set random due date"},
				{Key: "R", Desc: "edit recurrence"},
				{Key: "ctrl+r", Desc: "edit recurring series recurrence"},
				{Key: "t", Desc: "edit tags"},
				{Key: "J", Desc: "edit project"},
				{Key: "T", Desc: "convert first tag to project"},
				{Key: "a, A", Desc: "add/replace annotations"},
				{Key: "o", Desc: "open URL, @file, or Jira issue in browser"},
				{Key: "O<n>", Desc: "list URLs/@files and open the Nth (1-9)"},
			},
		},
		{
			Title: "Task Detail View",
			Items: []uihelp.Item{
				{Key: "↑/k, ↓/j", Desc: "select field (scrolls into view)"},
				{Key: "pgup/pgdn, b/space", Desc: "page up/down"},
				{Key: "ctrl+u/ctrl+d", Desc: "half page up/down"},
				{Key: "g/home, G/end", Desc: "first/last field"},
				{Key: "/", Desc: "search detail view"},
				{Key: "n, N", Desc: "next/previous match"},
				{Key: "i, Enter", Desc: "edit selected field"},
				{Key: "d, D, U", Desc: "done/delete/undo"},
				{Key: "o", Desc: "open URL, @file, or Jira issue in browser"},
				{Key: "O<n>", Desc: "list URLs/@files and open the Nth (1-9)"},
				{Key: "q, ESC", Desc: "back to table"},
			},
		},
		{
			Title: "View & Search",
			Items: []uihelp.Item{
				{Key: m.agentFilterHotkeyLabel(), Desc: "toggle +agent/-agent filter"},
				{Key: m.configuredHotkeys().Auto, Desc: "toggle +auto/-auto filter"},
				{Key: m.configuredHotkeys().Track, Desc: "toggle +track/-track filter"},
				{Key: m.configuredHotkeys().Blocked, Desc: "cycle blocked filter: +BLOCKED → -BLOCKED → off"},
				{Key: m.configuredHotkeys().Source, Desc: "cycle sources: tw/both/jira"},
				{Key: "f", Desc: "change filter"},
				{Key: "F", Desc: "select Jira filter"},
				{Key: ":", Desc: "run task command prompt"},
				{Key: ";", Desc: "run task command prompt for selected task"},
				{Key: "ctrl+o", Desc: "edit :prompt in $EDITOR"},
				{Key: "/, ?", Desc: "search"},
				{Key: "n, N", Desc: "next/previous match"},
				{Key: "space", Desc: "refresh tasks"},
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
				{Key: "ESC", Desc: "close dialogs/cancel"},
				{Key: "q", Desc: "quit"},
			},
		},
	}
}

func (m *Model) statusLine() string {
	status := fmt.Sprintf("Total:%d InProgress:%d Due:%d | press H for help", m.total, m.inProgress, m.due)
	if m.completed > 0 {
		status = fmt.Sprintf("Total:%d Done:%d InProgress:%d Due:%d | press H for help", m.total, m.completed, m.inProgress, m.due)
	}
	if msg := m.visibleStatusMsg(); msg != "" {
		status = msg
	}
	if token := m.jiraStatusToken(); token != "" {
		if width := m.tbl.Width(); width > 0 {
			token = ansi.Truncate(token, max(1, width/2), "…")
		}
		status = token + " " + status
		if width := m.tbl.Width(); width > 0 {
			status = ansi.Truncate(status, width, "…")
		}
	}
	return lipgloss.NewStyle().
		Foreground(lipgloss.Color(m.theme.StatusFG)).
		Background(lipgloss.Color(m.theme.StatusBG)).
		Width(m.tbl.Width()).
		Render(status)
}

func (m *Model) topStatusLine() string {
	line := fmt.Sprintf("Task Samurai %s", internal.Version)
	if len(m.filters) > 0 {
		line += " | filter: " + strings.Join(m.filters, " ")
	}
	if m.autoRefresh {
		interval := m.autoRefreshInterval
		if interval <= 0 {
			interval = autoRefreshDefaultInterval
		}
		line += fmt.Sprintf(" | auto-refresh: on (%s)", autoRefreshIntervalLabel(interval))
	}
	if m.completedWindow > 0 {
		line += fmt.Sprintf(" | completed: on (%s)", CompletedWindowLabel(m.completedWindow))
	}
	return lipgloss.NewStyle().
		Foreground(lipgloss.Color(m.theme.StatusFG)).
		Background(lipgloss.Color(m.theme.StatusBG)).
		Width(m.tbl.Width()).
		Render(line)
}

// formatDue returns a formatted due date string. Dates due today or tomorrow
// are returned as "today" or "tomorrow" respectively. Past due dates are
// highlighted in red.
func (m *Model) formatDue(s string, width int) string {
	val, days, ok := dueTextAndDays(s)
	if val == "" {
		return ""
	}
	if !ok {
		return val
	}

	style := lipgloss.NewStyle().Width(width)
	if days < 0 {
		style = style.Background(lipgloss.Color(m.theme.OverdueBG))
	}
	return style.Render(val)
}

func (m *Model) formatPriority(p string, width int) string {
	style := lipgloss.NewStyle().Width(width)
	switch p {
	case "L":
		style = style.Background(lipgloss.Color(m.theme.PrioLowBG))
	case "M":
		style = style.Background(lipgloss.Color(m.theme.PrioMedBG))
	case "H":
		style = style.Background(lipgloss.Color(m.theme.PrioHighBG))
	default:
		return p
	}
	return style.Render(p)
}

func (m *Model) formatUrgency(u string, width int) string {
	if w := width - len(u); w > 0 {
		u = strings.Repeat(" ", w) + u
	}
	return u
}

func (m *Model) dueView(showLabel bool) string {
	if showLabel {
		return fmt.Sprintf("due: %s", m.dueDate.Format("2006-01-02"))
	}
	return m.dueDate.Format("2006-01-02")
}

func (m *Model) priorityView(showLabel bool) string {
	var parts []string
	for i, p := range m.priorityChoices() {
		label := p
		if label == "" {
			label = "none"
		}
		style := lipgloss.NewStyle()
		if i == m.priorityIndex {
			style = style.Foreground(lipgloss.Color(m.theme.SelectedFG)).Background(lipgloss.Color(m.theme.SelectedBG))
		}
		parts = append(parts, style.Render(label))
	}
	if showLabel {
		return "priority: " + strings.Join(parts, " ")
	}
	return strings.Join(parts, " ")
}

func (m *Model) highlightCell(base lipgloss.Style, re *regexp.Regexp, raw string) string {
	if re == nil || !re.MatchString(raw) {
		return base.Render(raw)
	}

	highlight := lipgloss.NewStyle().Background(lipgloss.Color(m.theme.SearchBG)).Foreground(lipgloss.Color(m.theme.SearchFG))
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringIndex(raw, -1) {
		if loc[0] > last {
			b.WriteString(base.Render(raw[last:loc[0]]))
		}
		b.WriteString(highlight.Inherit(base).Render(raw[loc[0]:loc[1]]))
		last = loc[1]
	}
	if last < len(raw) {
		b.WriteString(base.Render(raw[last:]))
	}
	return b.String()
}

func (m *Model) highlightCellMatch(base lipgloss.Style, re *regexp.Regexp, raw, display string) string {
	if re != nil && re.MatchString(raw) {
		highlight := lipgloss.NewStyle().Background(lipgloss.Color(m.theme.SearchBG)).Foreground(lipgloss.Color(m.theme.SearchFG))
		return highlight.Inherit(base).Render(display)
	}
	return base.Render(display)
}

func (m *Model) taskToRowSearch(t task.Task, re *regexp.Regexp, styles atable.Styles, selectedCol int) atable.Row {
	completed := t.Status == "completed"
	rowStyle := lipgloss.NewStyle()
	if completed {
		// Completed-task indicator: dim grey text across the whole row, so
		// finished tasks read at a glance as "archived" next to the bright
		// pending ones. The description additionally gets a strikethrough
		// and the ID column shows a check mark instead of Taskwarrior's
		// meaningless ID 0 for completed tasks.
		rowStyle = rowStyle.Foreground(lipgloss.Color(m.theme.CompletedFG))
	} else if t.Start != "" {
		rowStyle = rowStyle.Background(lipgloss.Color(m.theme.StartBG))
	}
	if m.italicSupported && m.isBlockedTask(t) {
		// Blocked-task indicator: the whole row renders in italics (cursive)
		// so tasks waiting on an unfinished dependency read at a glance as
		// "on hold" next to actionable ones. Only applied when the terminal
		// advertised an italic mode, so plain terminals never see raw
		// escape sequences.
		rowStyle = rowStyle.Italic(true)
	}
	if t.ID == m.blinkID && m.blinkOn {
		rowStyle = rowStyle.Reverse(true)
	}
	if m.isPendingWrite(t) {
		// The row shows a change Taskwarrior has not written yet.
		rowStyle = rowStyle.Italic(true).Faint(true)
	}

	tags := strings.Join(taskDisplayTags(t), " ")
	urg := fmt.Sprintf("%.1f", t.Urgency)
	recur := taskDisplayRecur(t)

	var anns []string
	for _, a := range t.Annotations {
		anns = append(anns, a.Description)
	}

	cellStyle := rowStyle.Inherit(styles.Cell)
	selStyle := cellStyle.Inherit(styles.Selected)

	selLogical := -1
	if selectedCol >= 0 {
		selLogical = m.displayToLogical(selectedCol)
	}
	getStyle := func(logical int) lipgloss.Style {
		if logical == selLogical {
			return selStyle
		}
		return cellStyle
	}

	priStr := m.formatPriority(t.Priority, m.priWidth)
	idStr := getStyle(colID).Render(m.taskIDLabel(&t))
	if t.IDText != "" {
		idStr = m.highlightCell(getStyle(colID), re, t.IDText)
	}
	dueStr := m.formatDue(t.Due, m.dueWidth)
	if completed {
		// No overdue highlighting for finished tasks — a past due date on a
		// done task is not actionable information.
		dueStr = getStyle(colDue).Render(formatDueText(t.Due))
		// Plain priority text instead of the colour pill.
		priStr = getStyle(colPri).Render(t.Priority)
	}
	recurStr := m.highlightCell(getStyle(colRecur), re, recur)
	projStr := m.highlightCell(getStyle(colProject), re, taskDisplayProject(t))
	tagStr := m.highlightCell(getStyle(colTags), re, tags)
	annRaw := strings.Join(anns, "; ")
	annCount := ""
	if isJiraTask(&t) {
		annCount = formatWorkTime(t.JiraTimeSpent)
		annRaw = annCount
	} else if n := len(anns); n > 0 {
		annCount = strconv.FormatInt(int64(n), 16)
	}
	annStr := m.highlightCellMatch(getStyle(colAnnotations), re, annRaw, annCount)
	descStyle := getStyle(colDescription)
	if completed {
		// Strikethrough is the strongest "this is finished" cue in the row;
		// search matches keep their highlight on top of it.
		descStyle = descStyle.Strikethrough(true)
	}
	descStr := m.highlightCell(descStyle, re, t.Description)
	urgStr := getStyle(colUrgency).Render(m.formatUrgency(urg, m.urgWidth))

	cells := map[int]string{
		colPri:         priStr,
		colID:          idStr,
		colDue:         dueStr,
		colRecur:       recurStr,
		colProject:     projStr,
		colTags:        tagStr,
		colAnnotations: annStr,
		colDescription: descStr,
		colUrgency:     urgStr,
	}

	active := m.activeColumns()
	row := make(atable.Row, 0, len(active))
	for _, c := range active {
		row = append(row, cells[c])
	}
	return row
}

func (m *Model) expandedCellView() string {
	row := m.tbl.Cursor()
	col := m.tbl.ColumnCursor()
	if row < 0 || row >= len(m.tasks) || col < 0 {
		return ""
	}
	logical := m.displayToLogical(col)
	if logical < 0 {
		return ""
	}
	t := m.tasks[row]
	var val string
	switch logical {
	case colPri:
		val = ansi.Strip(m.formatPriority(t.Priority, m.priWidth))
	case colID:
		val = m.taskIDLabel(&t)
	case colDue:
		val = ansi.Strip(m.formatDue(t.Due, m.dueWidth))
	case colRecur:
		val = taskDisplayRecur(t)
	case colProject:
		val = taskDisplayProject(t)
	case colTags:
		val = strings.Join(taskDisplayTags(t), " ")
	case colAnnotations:
		if isJiraTask(&t) {
			val = formatWorkTime(t.JiraTimeSpent)
			break
		}
		var anns []string
		for _, a := range t.Annotations {
			anns = append(anns, a.Description)
		}
		val = strings.Join(anns, "; ")
	case colDescription:
		val = t.Description
	case colUrgency:
		val = fmt.Sprintf("%.1f", t.Urgency)
	}
	header := ""
	cols := m.tbl.Columns()
	if col >= 0 && col < len(cols) {
		header = cols[col].Title
	}
	if header != "" {
		val = header + ": " + val
	}
	style := lipgloss.NewStyle().Width(m.tbl.Width())
	return style.Render(val)
}

func (m *Model) updateSelectionHighlight(prevRow, newRow, prevCol, newCol int) {
	if m.searchRegex == nil {
		return
	}
	rows := m.tbl.Rows()
	if prevRow >= 0 && prevRow < len(rows) {
		rows[prevRow] = m.taskToRowSearch(m.tasks[prevRow], m.searchRegex, m.tblStyles, -1)
	}
	if newRow >= 0 && newRow < len(rows) {
		rows[newRow] = m.taskToRowSearch(m.tasks[newRow], m.searchRegex, m.tblStyles, newCol)
	}
	m.tbl.SetRows(rows)
}

func (m *Model) updateBlinkRow() {
	if m.blinkRow < 0 || m.blinkRow >= len(m.tasks) || m.tbl.Rows() == nil {
		return
	}
	rows := m.tbl.Rows()
	rows[m.blinkRow] = m.taskToRowSearch(m.tasks[m.blinkRow], m.searchRegex, m.tblStyles, -1)
	m.tbl.SetRows(rows)
}

// updateTableHeight recalculates the table height based on the current window
// size and which auxiliary views are open.
func (m *Model) updateTableHeight() {
	if m.windowHeight == 0 {
		return
	}
	h := m.windowHeight - 2 // space for top and bottom status bars
	if m.cellExpanded {
		h--
	}
	if m.worklog.editing || m.annotating || m.dueEditing || m.prioritySelecting || m.searching || m.descEditing || m.tagsEditing || m.recurEditing || m.projEditing || m.filterEditing || m.addingTask || m.shellActive {
		h--
	}
	if m.jira.picker.open {
		h -= lipgloss.Height(m.jiraFilterPickerView())
	}
	if h < 1 {
		h = 1
	}
	m.tbl.SetHeight(h)
}

func (m *Model) computeColumnWidths() {
	maxID := 1
	maxUrg := 0
	maxDue := 0
	maxRecur := 1
	maxTags := 0
	maxAnn := 1
	maxProj := 1
	for _, t := range m.tasks {
		if l := ansi.StringWidth(m.taskIDLabel(&t)); l > maxID {
			maxID = l
		}
		urg := fmt.Sprintf("%.1f", t.Urgency)
		if l := ansi.StringWidth(urg); l > maxUrg {
			maxUrg = l
		}
		due := formatDueText(t.Due)
		if l := ansi.StringWidth(due); l > maxDue {
			maxDue = l
		}
		if l := ansi.StringWidth(taskDisplayRecur(t)); l > maxRecur {
			maxRecur = l
		}
		if l := ansi.StringWidth(taskDisplayProject(t)); l > maxProj {
			maxProj = l
		}
		tags := strings.Join(taskDisplayTags(t), " ")
		if l := ansi.StringWidth(tags); l > maxTags {
			maxTags = l
		}
		annText := strconv.FormatInt(int64(len(t.Annotations)), 16)
		if isJiraTask(&t) {
			annText = formatWorkTime(t.JiraTimeSpent)
		}
		if l := ansi.StringWidth(annText); l > maxAnn {
			maxAnn = l
		}
	}

	m.idWidth = min(maxID, maxColumnWidth)
	m.priWidth = 1
	m.urgWidth = min(maxUrg, maxColumnWidth)
	m.dueWidth = min(maxDue, maxColumnWidth)
	m.recurWidth = min(maxRecur, maxColumnWidth)
	m.tagsWidth = min(maxTags, maxColumnWidth)
	m.annWidth = min(maxAnn, maxColumnWidth)
	m.projWidth = min(maxProj, maxColumnWidth)

	total := m.tbl.Width()
	if total == 0 {
		total = 80
	}
	active := m.activeColumns()
	base := 0
	for _, c := range active {
		if c == colDescription {
			continue
		}
		_, w := m.columnSpec(c)
		base += w
	}
	base += len(active) - 1 // spaces between columns
	m.descWidth = total - base
	if m.descWidth < 1 {
		m.descWidth = 1
	}

	if m.tbl.Columns() != nil {
		m.applyColumns()
	}
}

// activeColumns returns the logical column indices in display order.
// Compact view trims the table to Pri, Project, Description, Urg.
func (m *Model) activeColumns() []int {
	if m.compactView {
		return []int{colPri, colProject, colDescription, colUrgency}
	}
	return []int{colPri, colID, colDue, colRecur, colProject, colTags, colAnnotations, colDescription, colUrgency}
}

// columnSpec returns the header title and stored width for a logical column.
func (m *Model) columnSpec(logical int) (title string, width int) {
	switch logical {
	case colPri:
		return "Pri", m.priWidth
	case colID:
		return "ID", m.idWidth
	case colDue:
		return "Due", m.dueWidth
	case colRecur:
		title = m.sourceColumnTitle("Recur", "Assignee")
		if m.jira.source == nil || m.jira.view == "tw" {
			return title, m.recurWidth
		}
		return title, max(m.recurWidth, ansi.StringWidth(title))
	case colProject:
		title = m.sourceColumnTitle("Project", "Status")
		if m.jira.source == nil || m.jira.view == "tw" {
			return title, m.projWidth
		}
		return title, max(m.projWidth, ansi.StringWidth(title))
	case colTags:
		return "Tags", m.tagsWidth
	case colAnnotations:
		if m.jira.source != nil && m.jira.view != "tw" {
			title = m.sourceColumnTitle("Ann", "Logged")
			return title, max(m.annWidth, ansi.StringWidth(title))
		}
		return "Annotations", m.annWidth
	case colDescription:
		return "Description", m.descWidth
	case colUrgency:
		return "Urg", m.urgWidth
	}
	return "", 0
}

func (m *Model) buildColumns() []atable.Column {
	active := m.activeColumns()
	cols := make([]atable.Column, 0, len(active))
	for _, c := range active {
		title, width := m.columnSpec(c)
		cols = append(cols, atable.Column{Title: title, Width: width})
	}
	return cols
}

// displayToLogical maps a display (table) column index to its logical column.
func (m *Model) displayToLogical(display int) int {
	active := m.activeColumns()
	if display < 0 || display >= len(active) {
		return -1
	}
	return active[display]
}

// logicalToDisplay maps a logical column index to its display position, or -1
// when the column is not currently visible.
func (m *Model) logicalToDisplay(logical int) int {
	for i, c := range m.activeColumns() {
		if c == logical {
			return i
		}
	}
	return -1
}

func (m *Model) applyColumns() {
	m.tbl.SetColumns(m.buildColumns())
}

func (m *Model) applyTheme() {
	m.tblStyles.Header = m.tblStyles.Header.Foreground(lipgloss.Color(m.theme.HeaderFG))
	m.tblStyles.Selected = m.tblStyles.Selected.Foreground(lipgloss.Color(m.theme.SelectedFG)).Background(lipgloss.Color(m.theme.SelectedBG))
	m.tblStyles.Highlight = m.tblStyles.Highlight.Background(lipgloss.Color(m.theme.RowBG)).Foreground(lipgloss.Color(m.theme.RowFG))
	m.tbl.SetStyles(m.tblStyles)
}

// SetDisco enables or disables disco mode.
func (m *Model) SetDisco(d bool) {
	m.disco = d
}

// SetUltra enables or disables ultra mode, causing the UI to start directly
// in the ultra task list view instead of the default table view.
// When u is true, q quits the application immediately rather than returning
// to the table view, because there is no table view to return to. esc always
// cancels/closes overlays instead of quitting.
func (m *Model) SetUltra(u bool) {
	m.showUltra = u
	m.ultraStartup = u
}

// SetYouTubeBrowserCmd configures the browser command used specifically for
// YouTube links opened with the "o" key. An empty value (the default) means
// YouTube links are opened with the regular browser command like any other
// URL. Surrounding whitespace is trimmed so a blank flag value counts as unset.
func (m *Model) SetYouTubeBrowserCmd(cmd string) {
	m.youtubeBrowserCmd = strings.TrimSpace(cmd)
}

func sharedKeyBindingContains(key string) bool {
	for _, binding := range sharedKeyBindings {
		for _, candidate := range binding.keys {
			if candidate == key {
				return true
			}
		}
	}
	return false
}

func reservedAgentHotkeyContains(key string) bool {
	_, ok := reservedAgentHotkeys[key]
	return ok
}

func normalizeAgentFilterHotkey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" || len(key) == 1 {
		return key
	}
	lowerKey := strings.ToLower(key)
	switch lowerKey {
	case "down":
		return "down"
	case "end":
		return "end"
	case "enter", "ctrl+m":
		return "enter"
	case "esc", "escape":
		return "esc"
	case "home":
		return "home"
	case "left":
		return "left"
	case "pgdn", "pgdown":
		return "pgdn"
	case "pgup":
		return "pgup"
	case "right":
		return "right"
	case "space":
		return "space"
	case "shift+tab":
		return "shift+tab"
	case "tab", "ctrl+i":
		return "tab"
	case "up":
		return "up"
	}
	if strings.HasPrefix(lowerKey, "ctrl+") {
		return "ctrl+" + strings.ToLower(key[5:])
	}
	return key
}

var reservedAgentHotkeys = map[string]struct{}{
	"+":      {},
	"A":      {},
	"B":      {},
	"C":      {},
	"E":      {},
	"G":      {},
	"H":      {},
	"J":      {},
	"N":      {},
	"O":      {},
	"R":      {},
	"ctrl+r": {},
	"ctrl+c": {},
	"ctrl+u": {},
	"ctrl+d": {},
	"T":      {},
	"U":      {},
	"V":      {},
	"W":      {},
	"a":      {},
	"b":      {},
	"c":      {},
	"d":      {},
	"down":   {},
	"e":      {},
	"end":    {},
	"enter":  {},
	"esc":    {},
	"f":      {},
	"g":      {},
	"home":   {},
	"i":      {},
	"h":      {},
	"j":      {},
	"k":      {},
	"l":      {},
	"left":   {},
	"n":      {},
	"o":      {},
	"p":      {},
	"pgdn":   {},
	"pgdown": {},
	"pgup":   {},
	"q":      {},
	"r":      {},
	"right":  {},
	"s":      {},
	"space":  {},
	"t":      {},
	"u":      {},
	"up":     {},
	"w":      {},
	"x":      {},
	"?":      {},
	"/":      {},
}
