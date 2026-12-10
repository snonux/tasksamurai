package task

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// debugConfig groups the optional debug-logging state for the task package.
// Collecting related vars into a struct makes the mutable state explicit and
// allows the logger to be swapped or reset cleanly without touching unrelated
// package globals.
type debugConfig struct {
	// mu serializes writes and reconfiguration: task commands run inside
	// tea.Cmd goroutines, so several may log at the same time.
	mu     sync.Mutex
	writer io.Writer
	file   *os.File // tracked separately so it can be closed on reconfiguration
}

// dbg holds the active debug-logging configuration for this package.
// It is written only via SetDebugLog and read by logCommandStart/Done.
var dbg debugConfig

// SetDebugLog enables logging of executed commands to the given file.
// Passing an empty path disables logging and closes any previously opened file.
func SetDebugLog(path string) error {
	dbg.mu.Lock()
	defer dbg.mu.Unlock()
	// Close existing debug file if open before re-configuring.
	if dbg.file != nil {
		_ = dbg.file.Close()
		dbg.file = nil
		dbg.writer = nil
	}

	if path == "" {
		return nil
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	dbg.file = f
	dbg.writer = f
	return nil
}

// logCommandStart records a task invocation before it runs. A failed write is
// returned so callers can refuse to run a command they could not log.
func logCommandStart(args []string) error {
	dbg.mu.Lock()
	defer dbg.mu.Unlock()
	if dbg.writer == nil {
		return nil
	}
	if _, err := fmt.Fprintln(dbg.writer, "task "+strings.Join(args, " ")); err != nil {
		return fmt.Errorf("write debug log: %w", err)
	}
	return nil
}

// logCommandDone records how long a task invocation took and whether it
// failed. Durations are what make a slow Taskwarrior (large database, hooks,
// sync, a lock held by another process) visible in the debug log. Write
// errors are ignored here: the command already ran.
func logCommandDone(args []string, started time.Time, err error) {
	dbg.mu.Lock()
	defer dbg.mu.Unlock()
	if dbg.writer == nil {
		return
	}
	elapsed := time.Since(started).Round(time.Millisecond)
	outcome := "ok"
	if err != nil {
		outcome = "failed: " + err.Error()
	}
	_, _ = fmt.Fprintf(dbg.writer, "  -> %s in %s: task %s\n", outcome, elapsed, strings.Join(args, " "))
}
