package ui

import (
	"strings"
	"time"

	"git.buetow.org/tasksamurai/internal/task"
)

// Optimistic updates.
//
// A Taskwarrior write takes as long as task(1) takes: with a large database,
// hooks or sync that can be seconds. Waiting for it (and for the export that
// follows) before changing the screen is what made every edit feel slow.
//
// Instead the change is applied to the in-memory task list the moment the job
// is accepted, and the row is marked as pending until the job has run. The
// in-memory list is only a preview: every applied export replaces it
// wholesale, and an export is only ever applied when no writer is running or
// queued (startWantedReload), so it always reflects every submitted change.
// A failed job requests that export itself, which puts the real state back.

// localBaseTasks returns a copy of the Taskwarrior tasks behind the table:
// with Jira enabled the table also holds merged Jira rows, which
// processTasks adds again, so they must not be fed back in.
func (m *Model) localBaseTasks() []task.Task {
	if m.jira.source != nil {
		return cloneTasks(m.twTasks)
	}
	return cloneTasks(m.tasks)
}

// applyLocalTasks re-renders every view from a locally changed task list,
// exactly as an applied export would, without running task(1).
func (m *Model) applyLocalTasks(tasks []task.Task) {
	// Ultra membership is captured against the previous list: when an ultra
	// search regex is active, processTasks recomputes the indexes from it;
	// otherwise rebuildUltraFiltered maps the captured IDs back to indexes
	// and silently drops removed ones.
	data := reloadData{tasks: tasks, ultraFilterIDs: m.ultraFilteredTaskIDs()}
	m.processTasks(&data)
	m.renderTasks(data)
}

// rerenderLocal rebuilds the rows from the tasks already in memory. Search
// highlights and matches are derived from the rows, so applying or clearing
// a search needs no export.
func (m *Model) rerenderLocal() {
	m.applyLocalTasks(m.localBaseTasks())
}

// applyLocalPatch applies patch to the task with uuid and re-sorts, so the
// row shows its new value and position before Taskwarrior has written it.
func (m *Model) applyLocalPatch(uuid string, patch func(*task.Task)) {
	tasks := m.localBaseTasks()
	found := false
	for i := range tasks {
		if tasks[i].UUID == uuid {
			patch(&tasks[i])
			found = true
			break
		}
	}
	if !found {
		return
	}
	m.taskwarriorClient().SortTasks(tasks)
	m.applyLocalTasks(tasks)
}

// applyLocalDone shows uuid as done: removed from the pending list, or kept
// as a completed row when the completed-task window is on (the same list the
// export would return).
func (m *Model) applyLocalDone(uuid string) {
	if m.taskByUUID(uuid) == nil {
		// The confirming reload already took the row away.
		return
	}
	if m.completedWindow <= 0 {
		m.applyLocalDelete([]undoRestore{{uuid: uuid}})
		return
	}
	m.applyLocalPatch(uuid, func(t *task.Task) {
		t.Status = "completed"
		t.End = time.Now().UTC().Format(taskDateFormat)
		t.Start = ""
		// Completed tasks leave the working set; assignCompletedDisplayIDs
		// gives the row its display ID.
		t.ID = 0
	})
}

// uuidForAddress returns the UUID when addr names a task in the current list
// by UUID, and "" otherwise (numeric fallback addresses, unknown tasks).
func (m *Model) uuidForAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	if t := m.taskByUUID(addr); t != nil {
		return t.UUID
	}
	return ""
}

// isPendingWrite reports whether a change to t is still waiting to be written.
func (m *Model) isPendingWrite(t task.Task) bool {
	return t.UUID != "" && m.pendingUUIDs[t.UUID] > 0
}

// refreshPendingRow re-renders the table row of uuid after its pending state
// changed, so the marker appears and disappears without a full re-render.
func (m *Model) refreshPendingRow(uuid string) {
	rows := m.tbl.Rows()
	for i := range m.tasks {
		if m.tasks[i].UUID != uuid || i >= len(rows) {
			continue
		}
		rows[i] = m.taskToRowSearch(m.tasks[i], m.searchRegex, m.tblStyles, -1)
		m.tbl.SetRows(rows)
		m.updateSelectionHighlight(-1, m.tbl.Cursor(), 0, m.tbl.ColumnCursor())
		return
	}
}

// Patch helpers used by the mutation call sites. Dates use Taskwarrior's
// export format so the patched task renders like an exported one.

func patchStart(started bool) func(*task.Task) {
	return func(t *task.Task) {
		if started {
			t.Start = time.Now().UTC().Format(taskDateFormat)
			return
		}
		t.Start = ""
	}
}

// patchDue sets the due date from the picker's local YYYY-MM-DD value
// ("" removes it). Taskwarrior stores a bare date as local midnight.
func patchDue(due string) func(*task.Task) {
	return func(t *task.Task) {
		if due == "" {
			t.Due = ""
			return
		}
		day, err := time.ParseInLocation("2006-01-02", due, time.Local)
		if err != nil {
			return
		}
		t.Due = day.UTC().Format(taskDateFormat)
	}
}

func patchTags(adds, removes []string) func(*task.Task) {
	return func(t *task.Task) {
		tags := make([]string, 0, len(t.Tags)+len(adds))
		for _, tag := range t.Tags {
			if !containsString(removes, tag) {
				tags = append(tags, tag)
			}
		}
		for _, tag := range adds {
			if !containsString(tags, tag) {
				tags = append(tags, tag)
			}
		}
		t.Tags = tags
	}
}

func patchAnnotations(value string, replace bool) func(*task.Task) {
	return func(t *task.Task) {
		anns := append([]task.Annotation(nil), t.Annotations...)
		if replace {
			anns = nil
		}
		if value != "" {
			anns = append(anns, task.Annotation{
				Entry:       time.Now().UTC().Format(taskDateFormat),
				Description: value,
			})
		}
		t.Annotations = anns
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
