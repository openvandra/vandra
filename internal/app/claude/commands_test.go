package claude

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestDecodeCommandsSkipsMalformedEntries(t *testing.T) {
	got := decodeCommands(json.RawMessage(`[17, null, "text", [], {}, {"name":""}, {"name":9},
		{"name":"bad","description":17}, {"name":"bad","argumentHint":[]},
		{"name":"review","description":"Review changes","argumentHint":"[path]","aliases":["r"],"builtin":true},
		{"name":"notes"}]`))
	want := []*apppb.Command{{Name: "review", Description: "Review changes", ArgumentHint: "[path]"}, {Name: "notes"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
	for _, raw := range []string{"", "null", "17", "{}", `["unfinished"`} {
		if got := decodeCommands(json.RawMessage(raw)); got != nil {
			t.Fatalf("%q decoded as %v", raw, got)
		}
	}
	if got := decodeCommands(json.RawMessage("[]")); got == nil || len(got) != 0 {
		t.Fatalf("empty list %v", got)
	}
}

func TestDecodeCommandsBoundsListAndText(t *testing.T) {
	entries := []any{17, map[string]any{"description": "Missing name"}}
	for range maxCommands + 10 {
		entries = append(entries, map[string]any{
			"name": "review", "description": strings.Repeat("界", maxCommandDescription), "argumentHint": strings.Repeat("界", maxCommandHint),
		})
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeCommands(raw)
	if len(got) != maxCommands {
		t.Fatalf("commands %d, want %d", len(got), maxCommands)
	}
	for _, c := range got {
		if c.GetDescription() != strings.Repeat("界", maxCommandDescription/3) || c.GetArgumentHint() != strings.Repeat("界", maxCommandHint/3) ||
			!utf8.ValidString(c.GetDescription()) || !utf8.ValidString(c.GetArgumentHint()) {
			t.Fatalf("unbounded or invalid command %v", c)
		}
	}
}

func TestTurnReportsCommandsAtStart(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "quiet"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.commands, [][]*apppb.Command{initCommands()}) {
		t.Fatalf("commands %v", h.commands)
	}
}

func TestCommandsChangedReplacesListForThisAndNextTurn(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "change-commands"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn(ctx(t), "quiet"); err != nil {
		t.Fatal(err)
	}
	want := [][]*apppb.Command{initCommands(), changedCommands(), changedCommands()}
	if !reflect.DeepEqual(h.commands, want) || len(h.logLines()) != 1 {
		t.Fatalf("commands %v, launches %q", h.commands, h.logLines())
	}
}

func TestCommandsChangedBetweenTurnsIsKept(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "quiet"); err != nil {
		t.Fatal(err)
	}
	p := h.agent.procs[h.ref.ID].proc
	if _, err := p.control(ctx(t), map[string]any{"subtype": "change_commands"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn(ctx(t), "quiet"); err != nil {
		t.Fatal(err)
	}
	want := [][]*apppb.Command{initCommands(), changedCommands()}
	if !reflect.DeepEqual(h.commands, want) {
		t.Fatalf("commands %v", h.commands)
	}
}

func initCommands() []*apppb.Command {
	return []*apppb.Command{{Name: "review", Description: "Review changes", ArgumentHint: "[path]"}, {Name: "notes", Description: "Summarize notes"}}
}

func changedCommands() []*apppb.Command {
	return []*apppb.Command{{Name: "inspect", Description: "Inspect changes", ArgumentHint: "[target]"}}
}
