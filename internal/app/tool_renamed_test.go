package app

import "testing"

// An agent calling a tool by its old name learns the new one.
func TestNoToolNamesTheRenamedTool(t *testing.T) {
	if got := NoTool("session_start"); got != "no tool session_start: it is now session_create" {
		t.Errorf("renamed: %q", got)
	}
	if got := NoTool("made_up"); got != "no tool made_up" {
		t.Errorf("unknown: %q", got)
	}
	for old, now := range renamedTools {
		if New().toolFuncs[now] == nil {
			t.Errorf("%s names %s, which is not offered", old, now)
		}
	}
}
