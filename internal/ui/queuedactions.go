package ui

import (
	tea "charm.land/bubbletea/v2"
)

// Queued Taskwarrior writers.
//
// Taskwarrior's database must never see two writers at once, so every
// mutation, delete, undo, `:` command and `task edit` runs behind the
// single-flight gate (taskflight.go). The gate used to answer a busy state by
// dropping the key press with a "Busy: …" status, which is what made the TUI
// feel hung whenever task(1) was slow.
//
// Now every writer is a taskJob. A job that arrives while another writer is
// running is appended to m.jobs and started as soon as the gate is free, in
// submission order. The user never waits: the commit returns immediately, the
// row shows the optimistic value (optimistic.go) with a pending marker, and
// the status line reports how many changes are still unwritten.
//
// Jobs address their task by UUID, never by the numeric ID: an earlier job in
// the queue (done, delete) makes Taskwarrior renumber pending IDs, so an ID
// captured at press time may name a different task by the time the job runs.

// maxQueuedTaskJobs bounds the queue so a held-down key cannot pile up an
// unbounded backlog of writes.
const maxQueuedTaskJobs = 256

// taskJob is one serialized Taskwarrior writer.
type taskJob struct {
	// label is shown in the status line while the job runs or waits.
	label string
	// uuid is the task the job changes ("" for jobs without one target,
	// such as add, undo and `:` commands).
	uuid string
	// kind is the flight the job holds while running.
	kind taskFlightKind
	// patch applies the optimistic on-screen change once the job has been
	// accepted. It runs in Update, before the job's Cmd.
	patch func(m *Model)
	// start builds the job's Cmd after the flight is armed with gen. It runs
	// in Update and may read the model; the returned Cmd must not. A nil Cmd
	// means there was nothing to do and the flight is released at once.
	start func(m *Model, gen int) tea.Cmd
}

// Update handles every tea.Msg via update and then, once the Taskwarrior gate
// is free, starts the next queued writer or the owed reload. Draining after
// every message covers all the places a flight can end (each *DoneMsg
// handler, errors) without having to hook each of them.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	if model != tea.Model(m) {
		return model, cmd
	}
	if next := m.drainTaskJobs(); next != nil {
		cmd = tea.Batch(cmd, next)
	}
	return m, cmd
}

// submitTaskJob accepts a writer: it starts at once when the gate is free
// (cancelling a running reload, which is re-run afterwards) and otherwise
// waits in the queue. It reports false only when the queue is full, in which
// case nothing was changed and the caller keeps its input open.
func (m *Model) submitTaskJob(job taskJob) (tea.Cmd, bool) {
	queue := m.writerBusy() || len(m.jobs) > 0
	if queue && len(m.jobs) >= maxQueuedTaskJobs {
		m.statusMsg = "Too many unwritten changes; wait for Taskwarrior to catch up"
		return nil, false
	}
	// A new change means the user is still working: drop a pending
	// quit-when-written so the program does not exit under their hands.
	m.quitWhenDrained = false
	m.markPending(job.uuid, 1)
	if job.patch != nil {
		job.patch(m)
	}
	if queue {
		m.jobs = append(m.jobs, job)
		// The pending count is added by visibleStatusMsg.
		m.statusMsg = job.label
		return nil, true
	}
	return m.startTaskJob(job), true
}

// startTaskJob arms the gate for job and returns its Cmd. A running reload is
// cancelled first: reads always yield to the user's writes.
func (m *Model) startTaskJob(job taskJob) tea.Cmd {
	m.supersedeReload()
	if !m.beginTaskFlight(job.kind, job.label) {
		// Unreachable: callers only start a job when no writer holds the
		// gate. Release the pending marker rather than leaving it stuck.
		m.markPending(job.uuid, -1)
		m.statusMsg = "Error: could not start " + job.label
		return nil
	}
	m.initTaskContext()
	m.currentJobUUID = job.uuid
	cmd := job.start(m, m.taskOpGen)
	if cmd == nil {
		m.endTaskFlight()
		m.finishTaskJob(nil)
	}
	return cmd
}

// finishTaskJob records the end of the running writer. Call it right after
// endTaskFlight in each writer's DoneMsg handler. On failure the queued
// followers for the same task are dropped (they were typed against a state
// that never came to exist) and a reload is requested so the optimistic row
// is replaced by what Taskwarrior really holds.
func (m *Model) finishTaskJob(err error) {
	uuid := m.currentJobUUID
	m.currentJobUUID = ""
	m.markPending(uuid, -1)
	if err == nil {
		return
	}
	if uuid != "" && m.blinkUUID == uuid {
		// A failed done must not take its row off the list when the blink
		// ends; the reload below shows the task as it really is.
		m.blinkMarkDone = false
	}
	m.wantReload(reloadMeta{quiet: true})
	if uuid == "" {
		return
	}
	kept := m.jobs[:0]
	for _, job := range m.jobs {
		if job.uuid == uuid {
			m.markPending(uuid, -1)
			continue
		}
		kept = append(kept, job)
	}
	m.jobs = kept
}

// markPending adjusts the unfinished-writer count for uuid.
func (m *Model) markPending(uuid string, delta int) {
	if uuid == "" {
		return
	}
	if m.pendingUUIDs == nil {
		m.pendingUUIDs = make(map[string]int)
	}
	m.pendingUUIDs[uuid] += delta
	if m.pendingUUIDs[uuid] <= 0 {
		delete(m.pendingUUIDs, uuid)
	}
	m.refreshPendingRow(uuid)
}

// drainTaskJobs starts the next queued writer once the gate is free, then the
// owed reload once no writer is left, and finally honours a deferred quit.
func (m *Model) drainTaskJobs() tea.Cmd {
	for len(m.jobs) > 0 {
		if m.writerBusy() {
			return nil
		}
		job := m.jobs[0]
		m.jobs = m.jobs[1:]
		if cmd := m.startTaskJob(job); cmd != nil {
			return cmd
		}
		// The job had nothing to do (e.g. undo with an empty stack); keep
		// draining.
	}
	if m.writerBusy() {
		return nil
	}
	if m.quitWhenDrained {
		// Everything the user asked for is written; the reload would only
		// refresh a screen that is about to disappear.
		return m.quitNow()
	}
	if m.reloadWanted && m.taskFlight == taskFlightIdle {
		return m.startWantedReload()
	}
	return nil
}

// quitNow cancels outstanding Taskwarrior work and quits.
func (m *Model) quitNow() tea.Cmd {
	m.quitWhenDrained = false
	m.cancelTaskOperations()
	m.invalidateTaskFlights()
	return tea.Quit
}
