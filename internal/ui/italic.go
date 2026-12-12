package ui

import (
	"os"

	"github.com/xo/terminfo"
)

// detectItalicSupport reports whether the terminal identified by $TERM
// advertises an enter-italics capability (terminfo sitm). Blocked-task rows
// render in italics so waiting work reads at a glance, but a terminal without
// the capability would show the raw escape sequence instead of cursive text,
// so those rows stay plain.
func detectItalicSupport() bool {
	term := os.Getenv("TERM")
	if term == "" || term == "dumb" {
		return false
	}
	ti, err := terminfo.Load(term)
	if err != nil {
		return false
	}
	return len(ti.Strings[terminfo.EnterItalicsMode]) > 0
}
