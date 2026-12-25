package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestReadLocalSession(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidB, "hello")
	f.waitIdle(sidB)
	got := f.call(sidA, "session_read", map[string]any{"session": f.app.sessionURI(sidB)})
	turns := got["turns"].([]any)
	if got["title"] != "title b" || got["agent"] != "gate" || got["node"] != "this Node" || got["before"] != nil || len(turns) != 2 {
		t.Fatalf("read: %v", got)
	}
	if turns[0].(map[string]any)["role"] != "user" || turns[0].(map[string]any)["text"] != "hello" || turns[1].(map[string]any)["role"] != "assistant" || turns[1].(map[string]any)["text"] != "You said: hello" {
		t.Fatalf("turns: %v", turns)
	}
}

func TestReadOtherNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	two.send(sidB, "across")
	two.waitIdle(sidB)
	got := one.call(sidA, "session_read", map[string]any{"session": two.app.sessionURI(sidB)})
	if got["node"] != "two" || got["title"] != "title b" || len(got["turns"].([]any)) != 2 {
		t.Fatalf("read: %v", got)
	}
}

func TestReadRefused(t *testing.T) {
	f, _ := newMessagingFixture(t)
	other, _ := uri.Parse(f.app.sessionURI(sidB))
	other.Network[0] = 1
	unknown := "ccccccccccccccccccccccccca"
	for _, tc := range []struct{ name, session, before, code string }{
		{"network", other.String(), "", "invalid"},
		{"malformed", "not a uri", "", "invalid"},
		{"unknown", f.app.sessionURI(unknown), "", "not_found"},
		{"self", f.app.sessionURI(sidA), "", "self"},
		{"cursor", f.app.sessionURI(sidB), "bad", "invalid"},
		{"stale", f.app.sessionURI(sidB), "AQ.1", "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := json.Marshal(map[string]any{"session": tc.session, "before": tc.before})
			f.send(sidA, "call session_read "+string(b))
			f.waitIdle(sidA)
			want := "refused (" + tc.code + ")"
			if tc.code == "invalid" {
				// Wrong arguments may be put right and tried again.
				want = "error: invalid: "
			}
			if said := f.said(sidA); !strings.Contains(said, want) {
				t.Fatalf("read: %s", said)
			}
		})
	}
}

func TestReadPagingAndCut(t *testing.T) {
	f, _ := newMessagingFixture(t)
	for i := range 3 {
		f.send(sidB, fmt.Sprint("turn ", i))
		f.waitIdle(sidB)
	}
	before := ""
	for i := 2; i >= 0; i-- {
		got := f.call(sidA, "session_read", map[string]any{"session": f.app.sessionURI(sidB), "before": before, "limit": 2})
		turns := got["turns"].([]any)
		if len(turns) != 2 || turns[0].(map[string]any)["text"] != fmt.Sprint("turn ", i) {
			t.Fatalf("page: %v", got)
		}
		if i == 0 {
			if got["before"] != nil {
				t.Fatalf("earliest page: %v", got)
			}
		} else {
			before = got["before"].(string)
		}
	}
	f.send(sidB, strings.Repeat("界", 10000))
	f.waitIdle(sidB)
	got := f.call(sidA, "session_read", map[string]any{"session": f.app.sessionURI(sidB), "limit": 2})
	for _, turn := range got["turns"].([]any) {
		text := turn.(map[string]any)["text"].(string)
		if !strings.Contains(text, " … [cut,") || len([]rune(text)) > maxReadChars+50 {
			t.Fatalf("uncut text: %d characters", len([]rune(text)))
		}
	}
}

func TestReadCutsBeforeAReference(t *testing.T) {
	u := "vandra://networks/" + strings.Repeat("a", 52) + "/nodes/" + strings.Repeat("a", 26) + "/sessions/" + sidB
	tag := `<vandra-ref uri="` + u + `" title="B"/>`
	text := strings.Repeat("x", maxReadChars-10) + tag + strings.Repeat("y", 100)
	got, _ := readTurn(&apppb.Item{Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}})
	want := strings.Repeat("x", maxReadChars-10) + fmt.Sprintf(" … [cut, %d more characters]", len(tag)+100)
	if got.GetText() != want {
		t.Fatalf("read %q", got.GetText()[maxReadChars-20:])
	}
}

func TestReadReasoningTurn(t *testing.T) {
	got, ok := readTurn(&apppb.Item{Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: "  check boundary conditions  "}}})
	if !ok || got.GetRole() != "reasoning" || got.GetText() != "check boundary conditions" {
		t.Fatalf("reasoning turn: ok=%v got=%v", ok, got)
	}
	if _, ok := readTurn(&apppb.Item{Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: "   "}}}); ok {
		t.Fatalf("empty reasoning item should be omitted")
	}
	long := strings.Repeat("r", maxReadChars+50)
	cut, ok := readTurn(&apppb.Item{Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: long}}})
	if !ok || !strings.Contains(cut.GetText(), " … [cut, 50 more characters]") {
		t.Fatalf("expected truncated reasoning, got ok=%v text=%q", ok, cut.GetText())
	}
}
