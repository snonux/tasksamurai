package task

import "testing"

// TestParseExportOutputDepends checks that `task export`'s depends field
// (an array of dependency UUIDs) survives parsing, so the UI can show tasks
// blocked behind unfinished dependencies in italics.
func TestParseExportOutputDepends(t *testing.T) {
	in := "{\"uuid\":\"u1\",\"description\":\"blocker\",\"status\":\"pending\"}\n" +
		"{\"uuid\":\"u2\",\"description\":\"blocked\",\"status\":\"pending\",\"depends\":[\"u1\",\"u3\"]}\n" +
		"{\"uuid\":\"u3\",\"description\":\"no dependencies\",\"status\":\"pending\"}\n"
	tasks, err := parseExportOutput([]byte(in))
	if err != nil {
		t.Fatalf("parseExportOutput: %v", err)
	}
	if len(tasks) != 3 {
		t.Fatalf("parsed %d tasks, want 3", len(tasks))
	}
	if got := tasks[0].Depends; len(got) != 0 {
		t.Errorf("tasks[0].Depends = %v, want empty", got)
	}
	want := []string{"u1", "u3"}
	if got := tasks[1].Depends; len(got) != len(want) {
		t.Fatalf("tasks[1].Depends = %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("tasks[1].Depends[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	}
	if got := tasks[2].Depends; len(got) != 0 {
		t.Errorf("tasks[2].Depends = %v, want empty", got)
	}
}
