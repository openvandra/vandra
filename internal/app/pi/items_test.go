package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// What shows live while pi writes a reply is replaced by what its session
// file says once written, so both name each item alike.
func TestLiveItemsTakeTheirTranscriptIDs(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"role":"assistant","content":[],"timestamp":1700000000123}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"Look"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_end","contentIndex":0,"content":"Look first."}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"Let me"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":1,"content":"Let me check."}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":2,"id":"call_1","toolName":"bash"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":2,"delta":"{\"comm"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":2,"toolCall":{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"ls"}}}}`,
		`{"type":"message_end","message":{"role":"assistant","timestamp":1700000000123}}`,
		// Nothing more is live once the message is written.
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":3,"delta":"late"}}`,
	}
	out := &recorder{}
	var s streaming
	for _, e := range events {
		s.event(record{raw: []byte(e)}, out)
	}
	line := `{"type":"message","id":"ab12cd34","parentId":null,"timestamp":"2023-11-14T22:13:20.123Z","message":{"role":"assistant",` +
		`"content":[{"type":"thinking","thinking":"Look first."},{"type":"text","text":"Let me check."},{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"ls"}}],` +
		`"provider":"anthropic","model":"claude-sonnet-5-5","usage":{"input":10,"output":3,"cacheRead":0,"cacheWrite":0},"stopReason":"toolUse","timestamp":1700000000123}}`
	items, err := (&Agent{}).Project([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	var written []string
	for _, it := range items {
		written = append(written, it.GetId())
	}
	live := out.liveIDs()
	if len(live) == 0 {
		t.Fatal("nothing was live")
	}
	for _, id := range live {
		if !slices.Contains(written, id) {
			t.Errorf("live item %s is not in the transcript's %v", id, written)
		}
	}
	last := out.live[len(out.live)-1]
	if show(last) != "call:bash:ls" {
		t.Errorf("the call showed as %s", show(last))
	}
	var shown []string
	for _, it := range items {
		shown = append(shown, show(it))
	}
	want := []string{"think:Look first.", "agent:Let me check.", "call:bash:ls", "usage:10/3"}
	if !slices.Equal(shown, want) {
		t.Errorf("projected %v, want %v", shown, want)
	}
}

// A copy kept through one of the agent's replies is made by forking at
// the prompt after it; through the last reply, by copying the whole.
func TestForkFindsThePromptAfterTheReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"s1","timestamp":"2026-01-01T00:00:00Z","cwd":"/p"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"one","timestamp":1}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"1"}],"timestamp":2}}`,
		`{"type":"message","id":"u2","parentId":"a1","timestamp":"2026-01-01T00:00:03Z","message":{"role":"user","content":"two","timestamp":3}}`,
		`{"type":"message","id":"a2","parentId":"u2","timestamp":"2026-01-01T00:00:04Z","message":{"role":"assistant","content":[{"type":"text","text":"2"}],"timestamp":4}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for item, want := range map[string]string{blockID(2, 0): "u2", blockID(4, 0): ""} {
		got, err := nextPrompt(path, item)
		if err != nil || got != want {
			t.Errorf("fork at %s = %q, %v; want %q", item, got, err, want)
		}
	}
	for _, item := range []string{blockID(9, 0), userID(1), "x"} {
		if _, err := nextPrompt(path, item); err == nil {
			t.Errorf("forked at %s, which is no reply", item)
		}
	}
}

// Only Vandra's extension, by the turn's token, has the Node's tools run
// or a call allowed; another extension's dialog is the user's to answer.
func TestOnlyTheTurnsTokenReachesTheNode(t *testing.T) {
	var sent bytes.Buffer
	out := &recorder{answer: allow, answers: []*apppb.QuestionAnswer{{QuestionId: "answer", Text: "typed"}},
		call: func(context.Context, string, json.RawMessage) (string, error) { return "ran", nil }}
	tr := &turn{p: &process{stdin: nopCloser{&sent}}, out: out, config: turnConfig{Token: "right", Level: levelAsk}}
	title := func(token, kind string) string {
		b, _ := json.Marshal(map[string]any{"vandra": token, "kind": kind, "tool": "echo", "call": "c1", "args": map[string]any{}})
		return string(b)
	}
	tr.answer(t.Context(), uiRequest{ID: "1", Method: "editor", Title: title("wrong", "call")})
	tr.answer(t.Context(), uiRequest{ID: "2", Method: "editor", Title: title("right", "call")})
	tr.answer(t.Context(), uiRequest{ID: "3", Method: "select", Title: title("right", "permission"), Options: []string{allow, deny}})
	if len(out.calls) != 1 {
		t.Fatalf("the Node ran %v", out.calls)
	}
	var replies []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(sent.String()), "\n") {
		var m map[string]any
		_ = json.Unmarshal([]byte(l), &m)
		replies = append(replies, m)
	}
	if len(replies) != 3 || replies[0]["value"] != "typed" || replies[1]["value"] != `{"ok":true,"text":"ran"}` || replies[2]["value"] != allow {
		t.Errorf("replied %v", replies)
	}
	if len(out.asked) != 2 || out.asked[0].GetQuestions() == nil || out.asked[1].GetPermission() == nil {
		t.Errorf("asked %v", out.asked)
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// Signing in is told apart from a key by pi's credentials file, of which
// nothing but each entry's type is read.
func TestAccountTellsSignInsFromKeys(t *testing.T) {
	a := &Agent{Home: t.TempDir()}
	if got := accountLabel([]string{"anthropic"}, a.signIns()); got != "anthropic (API key)" {
		t.Errorf("without a credentials file: %q", got)
	}
	auth := `{"anthropic":{"type":"oauth","access":"synthetic"},"openai":{"type":"api_key","key":"synthetic"}}`
	if err := os.WriteFile(filepath.Join(a.Home, "auth.json"), []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := accountLabel([]string{"anthropic", "openai", "google"}, a.signIns()); got != "anthropic (sign-in), openai (API key), google (API key)" {
		t.Errorf("label %q", got)
	}
}

// Provider associations stay structured when model or provider ids contain
// separators that would make parsing the model id ambiguous.
func TestModelCatalogKeepsNativeAndCustomProviderAssociations(t *testing.T) {
	a := &Agent{}
	catalog := a.catalog([]availableModel{
		{ID: "model/one", Provider: "native/provider"},
		{ID: "custom-1", Provider: "magpie"},
	})
	if len(catalog.GetModels()) != 2 || len(catalog.GetOwnProviders()) != 2 {
		t.Fatalf("catalog %v", catalog)
	}
	if got, want := catalog.GetOwnProviders()[0].GetId(), "native/provider"; got != want {
		t.Fatalf("provider id %q, want %q", got, want)
	}
	if got, want := catalog.GetOwnProviders()[0].GetModels(), []string{"native/provider/model/one"}; !slices.Equal(got, want) {
		t.Fatalf("provider model ids %q, want %q", got, want)
	}
}

// A session_info entry names the session, as pi's /name writes it; other
// entries name none.
func TestSessionInfoNamesTheSession(t *testing.T) {
	a := &Agent{}
	if got := a.LineTitle([]byte(`{"type":"session_info","id":"i1","name":"Fix login"}`)); got != "Fix login" {
		t.Fatalf("named %q", got)
	}
	if got := a.LineTitle([]byte(`{"type":"message","name":"session_info"}`)); got != "" {
		t.Fatalf("a message named %q", got)
	}
}

func TestLargeCatalogKeepsLaterProvidersSelectable(t *testing.T) {
	var models []availableModel
	for i := range 3 * app.MaxOfferedModels {
		models = append(models, availableModel{Provider: "large", ID: fmt.Sprint(i)})
	}
	models = append(models, availableModel{Provider: "small", ID: "only"})
	catalog := (&Agent{}).catalog(models)
	if len(catalog.Models) != app.MaxOfferedModels || catalog.Models[0].Id != "large/0" || catalog.Models[app.MaxOfferedModels-1].Id != "small/only" {
		t.Fatalf("got %d models ending with %q", len(catalog.Models), catalog.Models[len(catalog.Models)-1].Id)
	}
	if len(catalog.OwnProviders) != 2 || !slices.Equal(catalog.OwnProviders[1].Models, []string{"small/only"}) {
		t.Fatal("missing provider association")
	}
}
