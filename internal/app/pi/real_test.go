//go:build pireal

package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
)

// These tests drive a real pi (scripts/test-pi.sh runs them in Docker)
// against fakeModel, a stand-in for an OpenAI-compatible endpoint.

// fakeModel answers the last user message: "run <command>" and "write
// <path>" use those tools, "node <text>" the Node's echo, "hang" never
// ends; anything else, or a tool's result, is answered in words.
func fakeModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	text := func(c json.RawMessage) string {
		var s string
		if json.Unmarshal(c, &s) == nil {
			return s
		}
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(c, &parts)
		var out []string
		for _, p := range parts {
			out = append(out, p.Text)
		}
		return strings.Join(out, "")
	}
	last := body.Messages[len(body.Messages)-1]
	w.Header().Set("content-type", "text/event-stream")
	flusher := w.(http.Flusher)
	send := func(delta map[string]any, finish any) {
		chunk := map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 1, "model": "fake-1",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
		if finish != nil {
			chunk["usage"] = map[string]any{"prompt_tokens": 20, "completion_tokens": 3, "total_tokens": 23}
		}
		b, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	call := func(name string, args map[string]any) {
		b, _ := json.Marshal(args)
		send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", time.Now().UnixNano()),
			"type": "function", "function": map[string]any{"name": name, "arguments": string(b)}}}}, nil)
		send(map[string]any{}, "tool_calls")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	say := func(s string) {
		send(map[string]any{"role": "assistant", "content": s}, nil)
		send(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	if last.Role != "user" {
		say("Done: " + strings.TrimSpace(text(last.Content)))
		return
	}
	prompt := text(last.Content)
	switch verb, rest, _ := strings.Cut(prompt, " "); verb {
	case "run":
		call("bash", map[string]any{"command": rest})
	case "write":
		call("write", map[string]any{"path": rest, "content": "written"})
	case "node":
		call(toolPrefix+"echo", map[string]any{"text": rest})
	case "hang":
		send(map[string]any{"role": "assistant", "content": "Working"}, nil)
		<-r.Context().Done()
	default:
		say("Heard: " + prompt)
	}
}

// realPi is pi as the tests drive it: the adapter itself, or, with
// VANDRA_PI_PLUGIN set, the adapter run as a plugin.
type realPi interface {
	app.Agent
	app.Steerer
	app.InstructedCompactor
	app.Modeled
	app.ModelCataloger
	app.Accounted
}

// asPlugin, set, makes the test binary the plugin.
const asPlugin = "VANDRA_PI_AS_PLUGIN"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "agent-hold" {
		if app.RunHolder(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv(asPlugin) != "" {
		err := agentplugin.Serve(func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
			dir := init.Dir
			a, err := New(dir, "")
			if err != nil {
				return nil, err
			}
			a.Holds = filepath.Join(dir, "holds")
			a.Holder = []string{os.Args[0], "agent-hold"}
			return a, a.CheckVersion(ctx)
		}, os.Stdin, os.Stdout)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func realAgent(t *testing.T) realPi {
	t.Helper()
	return realAgentWithModel(t, http.HandlerFunc(fakeModel))
}

func realAgentWithModel(t *testing.T, model http.Handler) realPi {
	t.Helper()
	srv := httptest.NewServer(model)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PI_TELEMETRY", "0")
	t.Setenv("PI_SKIP_VERSION_CHECK", "1")
	models := fmt.Sprintf(`{"providers":{"fake":{"baseUrl":%q,"api":"openai-completions","apiKey":"none","models":[{"id":"fake-1","name":"Fake One"}]}}}`, srv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("VANDRA_PI_PLUGIN") != "" {
		t.Setenv(asPlugin, "1")
		p, err := agentplugin.Start(t.Context(), "pi", []string{os.Args[0]}, agentplugin.Init{Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	a, err := New(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CheckVersion(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Holder = []string{os.Args[0], "agent-hold"}
	return a
}

func realSession(t *testing.T, level string) app.SessionRef {
	return app.SessionRef{ID: "s-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")), Cwd: t.TempDir(), Model: "fake/fake-1", Permission: level}
}

func ctxFor(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// turn runs a turn and returns s as bound.
func turnOn(t *testing.T, a realPi, s app.SessionRef, out *recorder, prompt string) app.SessionRef {
	t.Helper()
	if err := a.Turn(ctxFor(t), s, app.Prompt{Text: prompt}, out); err != nil {
		t.Fatalf("turn %q: %v", prompt, err)
	}
	if n := len(out.bound); n > 0 {
		s.Native = out.bound[n-1]
	}
	return s
}

// transcript is what s's session file shows.
func transcript(t *testing.T, a realPi, s app.SessionRef) []string {
	t.Helper()
	f, err := os.Open(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var shown []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, maxLine)
	for sc.Scan() {
		items, err := a.Project(sc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.GetUsage() == nil {
				shown = append(shown, show(it))
			}
		}
	}
	return shown
}

func TestRealTurn(t *testing.T) {
	a := realAgent(t)
	out := &recorder{}
	s := turnOn(t, a, realSession(t, levelAsk), out, "hello")
	if len(out.bound) != 1 || out.applied != 1 {
		t.Fatalf("bound %v, applied %d", out.bound, out.applied)
	}
	if got, want := transcript(t, a, s), []string{"user:hello", "agent:Heard: hello"}; !slices.Equal(got, want) {
		t.Errorf("transcript %v, want %v", got, want)
	}
	var written []string
	f, _ := os.ReadFile(a.Transcript(s).Path)
	for _, l := range strings.Split(string(f), "\n") {
		items, _ := a.Project([]byte(l))
		for _, it := range items {
			written = append(written, it.GetId())
		}
	}
	for _, id := range out.liveIDs() {
		if !slices.Contains(written, id) {
			t.Errorf("live %s never landed in %v", id, written)
		}
	}

	// The next turn goes on in the same session.
	out = &recorder{}
	s = turnOn(t, a, s, out, "again")
	if len(out.bound) != 0 {
		t.Errorf("a resumed session was bound again: %v", out.bound)
	}
	if got := transcript(t, a, s); len(got) != 4 || got[3] != "agent:Heard: again" {
		t.Errorf("transcript %v", got)
	}

	past, err := a.History(ctxFor(t), 10)
	if err != nil || len(past) != 1 || past[0].Native != s.Native || past[0].Title != "hello" || past[0].Cwd != s.Cwd {
		t.Errorf("history %+v, %v", past, err)
	}
	models, err := a.Models(ctxFor(t))
	if err != nil || !slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() == "fake/fake-1" }) {
		t.Errorf("models %v, %v", models, err)
	}
	if account, _, err := a.Account(ctxFor(t)); err != nil || account.GetLabel() != "fake (API key)" {
		t.Errorf("account %v, %v", account, err)
	}
}

// Each level holds pi's tools to it: asking, read-only, editing within
// the project, or anything.
func TestRealPermissions(t *testing.T) {
	a := realAgent(t)
	for _, tc := range []struct {
		level, answer, prompt string
		asks                  bool
		file                  string // made if the call ran
		ran                   bool
	}{
		{levelAsk, deny, "run touch made", true, "made", false},
		{levelAsk, allow, "run touch made", true, "made", true},
		{levelReadOnly, allow, "run touch made", false, "made", false},
		{levelReadOnly, allow, "write made", false, "made", false},
		{levelAutoEdit, deny, "write made", false, "made", true},
		{levelAutoEdit, deny, "write ../outside", true, "../outside", false},
		{levelAutoEdit, deny, "run touch made", true, "made", false},
		{levelFull, deny, "run touch made", false, "made", true},
	} {
		t.Run(tc.level+"-"+tc.answer+"-"+tc.prompt, func(t *testing.T) {
			s := realSession(t, tc.level)
			s.Cwd = filepath.Join(t.TempDir(), "project")
			if err := os.Mkdir(s.Cwd, 0o700); err != nil {
				t.Fatal(err)
			}
			out := &recorder{answer: tc.answer}
			turnOn(t, a, s, out, tc.prompt)
			if asked := len(out.asked) > 0; asked != tc.asks {
				t.Errorf("asked %v", out.asked)
			} else if asked && out.asked[0].GetCall() == "" || asked && !slices.ContainsFunc(out.live, func(it *apppb.Item) bool {
				return it.GetToolCall().GetCallId() == out.asked[0].GetCall()
			}) {
				// An approval is shown under the call it let run.
				t.Errorf("asked about call %q, none live", out.asked[0].GetCall())
			}
			_, err := os.Stat(filepath.Join(s.Cwd, tc.file))
			if ran := err == nil; ran != tc.ran {
				t.Errorf("ran %v, want %v", ran, tc.ran)
			}
		})
	}
}

func TestRealNodeTools(t *testing.T) {
	a := realAgent(t)
	s := realSession(t, levelAsk)
	s.Tools = []app.Tool{{Name: "echo", Description: "Echoes text", Schema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)}}
	out := &recorder{call: func(_ context.Context, tool string, args json.RawMessage) (string, error) {
		var a struct{ Text string }
		_ = json.Unmarshal(args, &a)
		return tool + "ed " + a.Text, nil
	}}
	s = turnOn(t, a, s, out, "node hi")
	if len(out.asked) != 0 || !slices.Equal(out.calls, []string{`echo{"text":"hi"}`}) {
		t.Errorf("asked %v, called %v", out.asked, out.calls)
	}
	want := []string{"user:node hi", "call:echo:echo:node", "result:false:echoed hi", "agent:Done: echoed hi"}
	if got := transcript(t, a, s); !slices.Equal(got, want) {
		t.Errorf("transcript %v, want %v", got, want)
	}

	// A failed call reaches the model as the tool's failure.
	out.call = func(context.Context, string, json.RawMessage) (string, error) { return "", errors.New("no such thing") }
	turnOn(t, a, s, out, "node again")
	if got := transcript(t, a, s); !slices.Contains(got, "result:true:no such thing") {
		t.Errorf("transcript %v", got)
	}
}

func TestRealInterrupt(t *testing.T) {
	a := realAgent(t)
	s := realSession(t, levelAsk)
	ctx, cancel := context.WithCancel(ctxFor(t))
	out := &recorder{onLive: func(it *apppb.Item) {
		if it.GetAgent().GetText() == "Working" {
			cancel()
		}
	}}
	err := a.Turn(ctx, s, app.Prompt{Text: "hang"}, out)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("turn ended with %v", err)
	}
	s.Native = out.bound[0]
	if got := transcript(t, a, s); !slices.Contains(got, "interrupted") {
		t.Errorf("transcript %v", got)
	}
	// It goes on after.
	turnOn(t, a, s, &recorder{}, "after")
}

func TestRealSteer(t *testing.T) {
	a := realAgent(t)
	s := realSession(t, levelFull)
	steered := make(chan error, 1)
	out := &recorder{onLive: func(it *apppb.Item) {
		if it.GetToolCall() != nil {
			go func() { steered <- a.Steer(ctxFor(t), s, app.Prompt{Text: "also this"}) }()
		}
	}}
	s = turnOn(t, a, s, out, "run sleep 2")
	if err := <-steered; err != nil {
		t.Fatal(err)
	}
	got := transcript(t, a, s)
	if !slices.Contains(got, "user:also this") || got[len(got)-1] != "agent:Heard: also this" {
		t.Errorf("transcript %v", got)
	}
	if err := a.Steer(ctxFor(t), s, app.Prompt{Text: "late"}); !errors.Is(err, app.ErrNoTurn) {
		t.Errorf("steered no turn: %v", err)
	}
}

// A copy keeps its original through the reply it was made at, and goes
// on as a session of its own.
func TestRealFork(t *testing.T) {
	a := realAgent(t)
	orig := turnOn(t, a, realSession(t, levelAsk), &recorder{}, "first")
	orig = turnOn(t, a, orig, &recorder{}, "second")
	var at string
	f, _ := os.ReadFile(a.Transcript(orig).Path)
	for _, l := range strings.Split(string(f), "\n") {
		items, _ := a.Project([]byte(l))
		for _, it := range items {
			if at == "" && it.GetAgent() != nil {
				at = it.GetId()
			}
		}
	}
	for _, tc := range []struct {
		at   string
		want []string
	}{
		{at, []string{"user:first", "agent:Heard: first", "user:third", "agent:Heard: third"}},
		{"", []string{"user:first", "agent:Heard: first", "user:second", "agent:Heard: second", "user:third", "agent:Heard: third"}},
	} {
		s := app.SessionRef{ID: "copy" + tc.at, Cwd: orig.Cwd, Model: orig.Model, ForkFrom: orig.Native, ForkAt: tc.at}
		out := &recorder{}
		s = turnOn(t, a, s, out, "third")
		if len(out.bound) != 1 || s.Native == orig.Native {
			t.Fatalf("bound %v", out.bound)
		}
		if got := transcript(t, a, s); !slices.Equal(got, tc.want) {
			t.Errorf("copy at %q: %v, want %v", tc.at, got, tc.want)
		}
	}
	if got := transcript(t, a, orig); len(got) != 4 {
		t.Errorf("the original changed: %v", got)
	}
}

func TestRealCompact(t *testing.T) {
	const guidance = "Retain project decisions"
	var seen atomic.Bool
	a := realAgentWithModel(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Error(err)
			return
		}
		if bytes.Contains(body, []byte(guidance)) {
			seen.Store(true)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		fakeModel(w, r)
	}))
	s := realSession(t, levelAsk)
	s.IdleCompact = true
	s = turnOn(t, a, s, &recorder{}, "hello")
	// pi keeps this much of the latest unsummarized: none here.
	settings := filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "settings.json")
	if err := os.WriteFile(settings, []byte(`{"compaction":{"keepRecentTokens":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	if err := a.CompactWithInstructions(ctxFor(t), s, rec, guidance); err != nil {
		t.Fatal(err)
	}
	if !seen.Load() {
		t.Fatal("compaction guidance did not reach the model")
	}
	if got := transcript(t, a, s); !slices.Contains(got, "compaction") {
		t.Errorf("transcript %v", got)
	}
	// Shown under way, then under the id of the entry pi wrote.
	var ids []string
	for _, it := range rec.live {
		if it.GetCompaction() != nil {
			ids = append(ids, it.GetId())
		}
	}
	if len(ids) != 2 || ids[0] != compactingID || ids[1] == compactingID || ids[1][0] != 'e' {
		t.Errorf("live compactions %v", ids)
	}
}

func TestRealNoModel(t *testing.T) {
	a := realAgent(t)
	if err := os.Remove(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "models.json")); err != nil {
		t.Fatal(err)
	}
	if account, _, err := a.Account(ctxFor(t)); !errors.Is(err, app.ErrSignedOut) {
		t.Errorf("account without a key: %v, %v", account, err)
	}
	s := realSession(t, levelAsk)
	s.Model = ""
	// pi picks a model of its own, which it has no key for.
	if err := a.Turn(ctxFor(t), s, app.Prompt{Text: "hello"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("turn without a model: %v", err)
	}
}

func TestRealBuiltinProviderWorksWithoutModelsJSON(t *testing.T) {
	a := realAgent(t)
	if err := os.Remove(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "models.json")); err != nil {
		t.Fatal(err)
	}
	writeOpenAIAuth(t)
	catalog, err := a.ModelCatalog(ctxFor(t))
	if err != nil || !slices.ContainsFunc(catalog.GetModels(), func(m *apppb.Model) bool {
		return strings.HasPrefix(m.GetId(), "openai/")
	}) {
		t.Fatalf("built-in models without models.json: %v, %v", catalog, err)
	}
	if !slices.ContainsFunc(catalog.GetOwnProviders(), func(p *apppb.AgentOwnProvider) bool {
		return p.GetId() == "openai" && len(p.GetModels()) > 0
	}) {
		t.Fatalf("built-in provider association: %v", catalog.GetOwnProviders())
	}
	account, _, err := a.Account(ctxFor(t))
	if err != nil || !strings.Contains(account.GetLabel(), "openai (API key)") {
		t.Fatalf("built-in account without models.json: %v, %v", account, err)
	}
}

func TestRealModelCatalogIncludesBuiltinAndCustomProviders(t *testing.T) {
	a := realAgent(t)
	writeOpenAIAuth(t)
	catalog, err := a.ModelCatalog(ctxFor(t))
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]bool{}
	for _, provider := range catalog.GetOwnProviders() {
		providers[provider.GetId()] = true
	}
	if !providers["openai"] || !providers["fake"] {
		t.Fatalf("built-in and custom providers: %v", catalog.GetOwnProviders())
	}
}

func writeOpenAIAuth(t *testing.T) {
	t.Helper()
	path := filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "auth.json")
	if err := os.WriteFile(path, []byte(`{"openai":{"type":"api_key","key":"synthetic"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeMessages stands in for a Messages API endpoint given Vandra as a
// provider: it lists one model and answers only key.
func fakeMessages(key string, models *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"proxied-1","display_name":"Proxied One"}]}`)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		*models = append(*models, body.Model)
		w.Header().Set("content-type", "text/event-stream")
		for _, e := range []string{
			`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"proxied-1","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Through the provider"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		} {
			var typ struct{ Type string }
			_ = json.Unmarshal([]byte(e), &typ)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ.Type, e)
		}
	}
}

// A session through a provider reaches its endpoint with the key from
// the provider's file, and the models it offers where none is listed;
// without the key the endpoint refuses it.
func TestRealProvider(t *testing.T) {
	a := realAgent(t)
	var models []string
	srv := httptest.NewServer(fakeMessages("synthetic-key", &models))
	t.Cleanup(srv.Close)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("synthetic-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := realSession(t, levelAsk)
	s.Model = ""
	s.Provider = &app.Provider{ID: "p1", Name: "Proxy", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Dialect: "anthropic.messages", BaseURL: srv.URL, SecretFile: secret}
	out := &recorder{}
	s = turnOn(t, a, s, out, "hello")
	if got := transcript(t, a, s); len(got) != 2 || got[1] != "agent:Through the provider" || !slices.Equal(models, []string{"proxied-1"}) {
		t.Errorf("transcript %v, models asked for %v", got, models)
	}

	s.Model = "fake/proxied-1" // one of pi's own, picked for the provider
	turnOn(t, a, s, out, "again")
	if !slices.Equal(models, []string{"proxied-1", "proxied-1"}) {
		t.Errorf("models asked for %v", models)
	}

	if err := os.WriteFile(secret, []byte("another-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(ctxFor(t), s, app.Prompt{Text: "refused"}, &recorder{}); err == nil {
		t.Error("a turn with the wrong key ran")
	}
}

func TestRealReattach(t *testing.T) {
	a := realAgent(t)
	s := realSession(t, levelAsk)
	ctx, cancel := context.WithCancelCause(ctxFor(t))
	out := &recorder{answer: allow, onLive: func(it *apppb.Item) {
		if it.GetToolCall() != nil {
			cancel(app.ErrDetached)
		}
	}}
	if err := a.Turn(ctx, s, app.Prompt{Text: "run sleep 2"}, out); !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	s.Native = out.bound[0]
	next := a
	if direct, ok := a.(*Agent); ok {
		next = &Agent{Command: direct.Command, Home: direct.Home, Sessions: direct.Sessions, Extension: direct.Extension, Holds: direct.holdsDir}
	}
	if len(out.receipts) != 1 {
		t.Fatalf("receipts %v", out.receipts)
	}
	// Another execution's turn is not followed, nor its pi touched.
	other := s
	other.Receipt = "0123456789abcdef0123456789abcdef"
	if err := next.(app.Reattacher).Reattach(ctxFor(t), other, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("another execution's turn: %v", err)
	}
	s.Receipt = out.receipts[0]
	resumed := &recorder{answer: allow}
	if err := next.(app.Reattacher).Reattach(ctxFor(t), s, resumed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resumed.receipts, out.receipts) {
		t.Fatalf("followed again with %v, acknowledged %v", resumed.receipts, out.receipts)
	}
	// Ended, the execution answers for its receipt no more.
	if err := next.(app.Reattacher).Reattach(ctxFor(t), s, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("an ended execution: %v", err)
	}
	if got := transcript(t, next, s); !slices.Contains(got, "agent:Done: (no output)") {
		t.Fatalf("transcript %v", got)
	}
	s.ID += "-missing"
	if err := next.(app.Reattacher).Reattach(ctxFor(t), s, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("ended turn: %v", err)
	}
}
