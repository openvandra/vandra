package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// A row is written as a process comes, changes by more than a little or
// starts anew, and deleted as it goes; memory moving a little writes
// nothing.
func TestProcessRowsChangeOnlyByMoreThanALittle(t *testing.T) {
	const mib = 1 << 20
	shown := map[string]*apppb.AgentProcess{
		"steady": {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"grown":  {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"anew":   {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"gone":   {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
	}
	now := map[string]*apppb.AgentProcess{
		"steady": {RssBytes: 410 * mib, StartedMs: 1, Processes: 3},
		"grown":  {RssBytes: 430 * mib, StartedMs: 1, Processes: 3},
		"anew":   {RssBytes: 400 * mib, StartedMs: 2, Processes: 3},
		"new":    {RssBytes: 100 * mib, StartedMs: 3, Processes: 1},
	}
	set, gone := processChanges(shown, now)
	if len(set) != 3 || set["grown"] == nil || set["anew"] == nil || set["new"] == nil {
		t.Fatalf("wrote %v", set)
	}
	if len(gone) != 1 || gone[0] != "gone" {
		t.Fatalf("deleted %v", gone)
	}
}
