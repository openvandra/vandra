package main

import (
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// What an agent wrote in a link reaches the terminal without anything a
// terminal acts on.
func TestPromptsListKeepsAgentTextInert(t *testing.T) {
	now := time.Now()
	var out strings.Builder
	writePrompts(&out, []*apppb.ListedPrompt{{
		Session: "vandra://s",
		Prompt: &apppb.Prompt{Id: "p1", ExpiresMs: now.Add(time.Minute).UnixMilli(), Kind: &apppb.Prompt_Link{Link: &apppb.LinkPrompt{
			Title: "Sign in\x1b]52;c;cHduZWQ=\x07", Reason: "line\nbreak\u202e", Host: "example.com",
		}}},
	}}, now)
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07\u202e") || !strings.Contains(got, "line break") || !strings.Contains(got, "[example.com]") {
		t.Fatalf("listed %q", got)
	}
}
