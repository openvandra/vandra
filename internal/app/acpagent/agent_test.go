package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

// fakeEnv, set, makes the test binary the fake agent, with these options.
const fakeEnv = "VANDRA_FAKE_ACP"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "agent-hold" {
		if err := agentprocess.RunHolder(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "acp-mcp" {
		if err := BridgeMCP(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if o := os.Getenv(fakeEnv); o != "" {
		var opts fakeacp.Options
		_ = json.Unmarshal([]byte(o), &opts)
		if fakeacp.Serve(os.Stdin, os.Stdout, opts) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fake(t *testing.T, o fakeacp.Options) *Agent {
	t.Helper()
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	b, _ := json.Marshal(o)
	a, err := New(ctx(t), Config{
		Name:    "Fake",
		Command: acp.Command{Path: os.Args[0], Env: fakeChildEnv(fakeEnv + "=" + string(b))},
		Dir:     t.TempDir(),
		Version: "1.2.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// withFastRaceExit sets atexit_sleep_ms=0 in GORACE unless already configured.
// Under -race on Linux, TSan's default 1s atexit sleep runs on every spawned
// fakeacp/acp-mcp/agent-hold subprocess exit, turning -count=10 into >10m.
func withFastRaceExit(cur string) string {
	tokens := splitGoRaceOptions(cur)
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "atexit_sleep_ms=") {
			return cur
		}
	}
	if len(tokens) == 0 {
		return "atexit_sleep_ms=0"
	}
	return cur + " atexit_sleep_ms=0"
}

// splitGoRaceOptions splits GORACE options on whitespace, ':' and ',' outside
// single or double quotes, matching TSan's flag parser.
func splitGoRaceOptions(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if quote != 0 {
			cur.WriteRune(r)
			if r == quote {
				quote = 0
			}
			continue
		}
		switch {
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == ':' || r == ',' || unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return tokens
}

func isGoRaceKey(k string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(k, "GORACE")
	}
	return k == "GORACE"
}

func fakeChildEnv(extra ...string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+len(extra)+1)
	cur := ""
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok && isGoRaceKey(k) {
			cur = v
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GORACE="+withFastRaceExit(cur))
	return append(env, extra...)
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// output records what a turn reports.
type output struct {
	mu        sync.Mutex
	bound     string
	applied   bool
	live      []*apppb.Item
	withdrawn []string
	commands  []*apppb.Command
	asked     chan *apppb.Request
	answer    func(*apppb.Request) app.Answer
}

func (o *output) Live(l app.Live) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if l.Replaces != "" {
		o.withdrawn = append(o.withdrawn, l.Replaces)
	}
	o.live = append(o.live, l.Item)
	return nil
}

func (o *output) Ask(ctx context.Context, r *apppb.Request) (app.Answer, error) {
	if o.asked != nil {
		o.asked <- r
	}
	if o.answer == nil {
		<-ctx.Done()
		return app.Answer{}, ctx.Err()
	}
	return o.answer(r), nil
}

func (o *output) Bind(native string) error { o.bound = native; return nil }
func (o *output) Submitted()               {}

func (o *output) Applied() error     { o.applied = true; return nil }
func (o *output) Alive()             {}
func (o *output) Moved(string) error { return nil }
func (o *output) Commands(list []*apppb.Command) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.commands = list
	return nil
}
func (o *output) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error   { return nil }
func (o *output) Limits([]*apppb.LimitWindow) error                             { return nil }
func (o *output) Call(context.Context, string, json.RawMessage) (string, error) { return "", nil }

// items projects a session's transcript.
func items(t *testing.T, a *Agent, s app.SessionRef) []*apppb.Item {
	t.Helper()
	f, err := os.Open(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []*apppb.Item
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		got, err := a.Project(sc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	return out
}

func summary(items []*apppb.Item) string {
	var out []string
	for _, it := range items {
		switch k := it.Kind.(type) {
		case *apppb.Item_User:
			out = append(out, "user:"+k.User.Text)
		case *apppb.Item_Agent:
			out = append(out, "agent:"+k.Agent.Text)
		case *apppb.Item_Reasoning:
			out = append(out, "thought:"+k.Reasoning.Text)
		case *apppb.Item_ToolCall:
			out = append(out, "call:"+k.ToolCall.Title)
		case *apppb.Item_ToolResult:
			r := "result:" + k.ToolResult.Output
			if k.ToolResult.Error {
				r += "!"
			}
			out = append(out, r)
		case *apppb.Item_Usage:
			out = append(out, "usage")
		case *apppb.Item_Interruption:
			out = append(out, "interrupted")
		case *apppb.Item_Compaction:
			out = append(out, "compaction")
		}
	}
	return strings.Join(out, " | ")
}

func TestATurnRecordsWhatTheAgentSaid(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	if out.bound == "" || !out.applied || len(out.commands) != 1 || out.commands[0].Name != "help" {
		t.Fatalf("bound %q, applied %v, commands %v", out.bound, out.applied, out.commands)
	}
	s.Native = out.bound
	got := items(t, a, s)
	if want := "user:hello | thought:Thinking | agent:Heard: hello | usage"; summary(got) != want {
		t.Fatalf("transcript %s", summary(got))
	}
	if u := got[3].GetUsage(); u.Input != 100 || u.CacheRead != 40 || u.Output != 7 || u.Window != 200000 {
		t.Fatalf("usage %v", u)
	}
	// What was shown live is what the transcript keeps, by id.
	reply := got[2]
	var shown *apppb.Item
	for _, it := range out.live {
		if it.Id == reply.Id {
			shown = it
		}
	}
	if shown.GetAgent().GetText() != "Heard: hello" {
		t.Fatalf("live %v", out.live)
	}

	// After its program restarts, the session is resumed.
	a.Close()
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "again"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if got := summary(items(t, a, s)); !strings.HasSuffix(got, "user:again | thought:Thinking | agent:Heard: again | usage") {
		t.Fatalf("transcript %s", got)
	}
}

func TestPermissionRequestsAskThePerson(t *testing.T) {
	for _, tc := range []struct {
		option, want string
	}{
		{"allow", "call:ls | result:ran: ls | agent:Ran it."},
		{"deny", "call:ls | result:denied! | agent:Not allowed."},
		// An answer that is none of its options is the agent's rejection.
		{"", "call:ls | result:denied! | agent:Not allowed."},
	} {
		a := fake(t, fakeacp.Options{})
		out := &output{asked: make(chan *apppb.Request, 1), answer: func(*apppb.Request) app.Answer { return app.Answer{Option: tc.option} }}
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "run ls"}, out); err != nil {
			t.Fatal(err)
		}
		r := <-out.asked
		p := r.GetPermission()
		if r.Call == "" || r.Id != "acp:"+r.Call || p.Title != "ls" || p.Input != `{"command":"ls"}` ||
			len(p.Options) != 2 || p.Options[0].Kind != apppb.OptionKind_OPTION_KIND_ALLOW_ONCE || p.Options[1].Kind != apppb.OptionKind_OPTION_KIND_REJECT {
			t.Fatalf("asked %v", r)
		}
		s.Native = out.bound
		if got := summary(items(t, a, s)); !strings.Contains(got, tc.want) {
			t.Fatalf("answered %q: %s", tc.option, got)
		}
	}
}

func TestStoppingATurnCancelsIt(t *testing.T) {
	for _, prompt := range []string{"wait", "run sleep 100"} {
		a := fake(t, fakeacp.Options{})
		out := &output{asked: make(chan *apppb.Request, 1)}
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
		turn, stop := context.WithCancel(ctx(t))
		done := make(chan error, 1)
		go func() { done <- a.Turn(turn, s, app.Prompt{Text: prompt}, out) }()
		if prompt == "wait" {
			for !strings.Contains(summary(liveOf(out)), "agent:Working") {
				time.Sleep(10 * time.Millisecond)
			}
		} else {
			<-out.asked
		}
		stop()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("%s: stopped with %v", prompt, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the turn did not stop", prompt)
		}
		s.Native = out.bound
		if got := summary(items(t, a, s)); !strings.Contains(got, "interrupted") {
			t.Fatalf("%s: %s", prompt, got)
		}
	}
}

func liveOf(o *output) []*apppb.Item {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]*apppb.Item(nil), o.live...)
}

func TestItDoesOnlyWhatInitializeSays(t *testing.T) {
	bare := fake(t, fakeacp.Options{Bare: true})
	if past, err := bare.History(ctx(t), 10); err != nil || past != nil {
		t.Fatalf("history %v, %v", past, err)
	}
	out := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	if err := bare.Turn(ctx(t), s, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	bare.Close()
	s.Native = out.bound
	if err := bare.Turn(ctx(t), s, app.Prompt{Text: "hi"}, &output{}); !errors.Is(err, ErrCannotContinue) {
		t.Fatalf("went on with %v", err)
	}

	// One that lists sessions has history, including those it ran
	// without Vandra.
	full := fake(t, fakeacp.Options{})
	p, err := full.Process(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	outside, err := p.NewSession(ctx(t), "/elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Prompt(ctx(t), acp.PromptRequest{SessionID: outside.SessionID, Prompt: []acp.ContentBlock{{Type: "text", Text: "outside"}}}); err != nil {
		t.Fatal(err)
	}
	if err := full.Turn(ctx(t), app.SessionRef{ID: "v2", Cwd: "/w"}, app.Prompt{Text: "inside"}, &output{}); err != nil {
		t.Fatal(err)
	}
	past, err := full.History(ctx(t), 10)
	if err != nil || len(past) != 2 || past[0].Title != "inside" || past[0].Cwd != "/w" || past[1].Native != outside.SessionID || past[0].Updated.IsZero() {
		t.Fatalf("history %v, %v", past, err)
	}
}

func TestATranscriptIsFilledFromTheAgentsReplay(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	p, err := a.Process(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	outside, err := p.NewSession(ctx(t), "/elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Prompt(ctx(t), acp.PromptRequest{SessionID: outside.SessionID, Prompt: []acp.ContentBlock{{Type: "text", Text: "outside"}}}); err != nil {
		t.Fatal(err)
	}
	s := app.SessionRef{ID: "v1", Native: outside.SessionID, Cwd: "/elsewhere"}
	path := a.Transcript(s).Path
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no transcript")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := summary(items(t, a, s)); got != "user:outside | agent:Heard: outside" {
		t.Fatalf("transcript %s", got)
	}
	// Going on with it adds to the replay rather than replaying it again.
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "more"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if got := summary(items(t, a, s)); got != "user:outside | agent:Heard: outside | user:more | thought:Thinking | agent:Heard: more | usage" {
		t.Fatalf("transcript %s", got)
	}
}

func TestAProgramThatEndsIsStartedAgain(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "exit"}, &output{}); err == nil || !strings.Contains(err.Error(), "exit") {
		t.Fatalf("turn ended with %v", err)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "v2", Cwd: t.TempDir()}, app.Prompt{Text: "hi"}, &output{}); err != nil {
		t.Fatal(err)
	}
}

// An agent that goes on by itself with a turn it was stopped in, as it
// loads the session, is stopped before it runs a tool: whether it loads
// to fill a transcript or to go on with the session in a turn.
func TestATurnTheAgentGoesOnWithByItselfIsStopped(t *testing.T) {
	stopped := func(t *testing.T, dir string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, "stopped")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("not stopped")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := os.Stat(filepath.Join(dir, "went-on")); err == nil {
			t.Fatal("it went on")
		}
	}
	stopTurn := func(t *testing.T, a *Agent, s app.SessionRef) string {
		t.Helper()
		out := &output{}
		turn, stop := context.WithCancel(ctx(t))
		done := make(chan error, 1)
		go func() { done <- a.Turn(turn, s, app.Prompt{Text: "wait"}, out) }()
		for !strings.Contains(summary(liveOf(out)), "Working") {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("stopped with %v", err)
		}
		return out.bound
	}

	t.Run("filling a transcript", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{GoesOn: true, Dir: dir})
		native := stopTurn(t, a, app.SessionRef{ID: "v1", Cwd: "/w"})
		a.Close()
		// Another plugin directory has no transcript of it.
		b := fake(t, fakeacp.Options{GoesOn: true, Dir: dir})
		s := app.SessionRef{ID: "v1", Native: native, Cwd: "/w"}
		b.Transcript(s)
		stopped(t, dir)
		if got := summary(items(t, b, s)); strings.Contains(got, "Going on") {
			t.Fatalf("transcript %s", got)
		}
	})
	t.Run("going on in a turn", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{GoesOn: true, NoResume: true, Dir: dir})
		s := app.SessionRef{ID: "v1", Cwd: "/w"}
		s.Native = stopTurn(t, a, s)
		a.Close()
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, &output{}); err != nil {
			t.Fatal(err)
		}
		stopped(t, dir)
		if got := summary(items(t, a, s)); strings.Contains(got, "Going on") || !strings.HasSuffix(got, "agent:Heard: hi | usage") {
			t.Fatalf("transcript %s", got)
		}
	})
}

func TestRejectedSelectionNamesOptionAndPreservesRPCError(t *testing.T) {
	for _, tc := range []struct{ model, effort, want string }{
		{"retired", "", `model "retired"`},
		{"", "unknown", `effort "unknown"`},
	} {
		a := fake(t, fakeacp.Options{})
		a.ModelOption, a.EffortOption = "removed_model", "removed_effort"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: tc.model, Effort: tc.effort}
		err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, &output{})
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected rejection of %s, got %v", tc.want, err)
		}
	}
}

func TestFakeChildEnvSetsFastRaceExitWithoutDuplicates(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "atexit_sleep_ms=0"},
		{"   ", "atexit_sleep_ms=0"},
		{"halt_on_error=1", "halt_on_error=1 atexit_sleep_ms=0"},
		{"atexit_sleep_ms=250 halt_on_error=1", "atexit_sleep_ms=250 halt_on_error=1"},
		{"halt_on_error=1:atexit_sleep_ms=250", "halt_on_error=1:atexit_sleep_ms=250"},
		{"halt_on_error=1,atexit_sleep_ms=250", "halt_on_error=1,atexit_sleep_ms=250"},
		{`log_path="/tmp/atexit_sleep_ms=1"`, `log_path="/tmp/atexit_sleep_ms=1" atexit_sleep_ms=0`},
		{`log_path="/tmp/a:atexit_sleep_ms=1"`, `log_path="/tmp/a:atexit_sleep_ms=1" atexit_sleep_ms=0`},
		{`log_path='/tmp/a,atexit_sleep_ms=1'`, `log_path='/tmp/a,atexit_sleep_ms=1' atexit_sleep_ms=0`},
	} {
		if got := withFastRaceExit(tc.in); got != tc.want {
			t.Errorf("withFastRaceExit(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	t.Setenv("GORACE", "halt_on_error=1")
	if runtime.GOOS != "windows" {
		t.Setenv("gorace", "exitcode=0")
	}
	env := fakeChildEnv("X=1")
	var gorace, lower []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch {
		case isGoRaceKey(k):
			gorace = append(gorace, v)
		case k == "gorace":
			lower = append(lower, v)
		}
	}
	if len(gorace) != 1 || gorace[0] != "halt_on_error=1 atexit_sleep_ms=0" {
		t.Fatalf("GORACE entries = %q, want single merged entry", gorace)
	}
	if runtime.GOOS != "windows" && (len(lower) != 1 || lower[0] != "exitcode=0") {
		t.Fatalf("lowercase gorace entries = %q, want preserved [exitcode=0]", lower)
	}
}

func TestZeroOutputPromptFailureLeavesTranscriptUnwritten(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}

	// First turn fails in session/prompt before producing any update: nothing
	// is written to the transcript so the Node keeps the turn unrecorded.
	out := &output{}
	err := a.Turn(ctx(t), s, app.Prompt{Text: "fail model unavailable"}, out)
	if err == nil || !strings.Contains(err.Error(), "model unavailable") {
		t.Fatalf("expected model unavailable error, got %v", err)
	}
	s.Native = out.bound
	if _, statErr := os.Stat(a.Transcript(s).Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no transcript file on zero-output failure, got stat err %v", statErr)
	}

	// A failure after the agent already emitted output still records both the
	// user prompt and the partial output.
	err = a.Turn(ctx(t), s, app.Prompt{Text: "fail-after upstream reset"}, &output{})
	if err == nil || !strings.Contains(err.Error(), "upstream reset") {
		t.Fatalf("expected upstream reset error, got %v", err)
	}
	got := summary(items(t, a, s))
	if !strings.Contains(got, "user:fail-after upstream reset") || !strings.Contains(got, "agent:Partial") {
		t.Fatalf("expected user and partial agent output in transcript, got %q", got)
	}
}

func TestAllowProviderAndSharedTranscriptDir(t *testing.T) {
	// Default config rejects sessions carrying a provider.
	plain := fake(t, fakeacp.Options{})
	if err := plain.Turn(ctx(t), app.SessionRef{
		ID:       "v1",
		Cwd:      t.TempDir(),
		Provider: &app.Provider{ID: "acct1", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT},
	}, app.Prompt{Text: "hi"}, &output{}); err == nil {
		t.Fatal("Turn accepted provider without AllowProvider")
	}

	sharedDir := t.TempDir()
	ownDir := t.TempDir()
	b, _ := json.Marshal(fakeacp.Options{Dir: t.TempDir()})
	var idleCalls int
	var idleMu sync.Mutex
	a, err := New(ctx(t), Config{
		Name:          "Fake",
		Lazy:          true,
		Command:       acp.Command{Path: os.Args[0], Env: fakeChildEnv(fakeEnv + "=" + string(b))},
		Dir:           ownDir,
		TranscriptDir: sharedDir,
		AllowProvider: true,
		Version:       "1.2.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.OnIdle = func() {
		idleMu.Lock()
		idleCalls++
		idleMu.Unlock()
	}

	out := &output{}
	s := app.SessionRef{
		ID:       "v2",
		Cwd:      t.TempDir(),
		Provider: &app.Provider{ID: "acct1", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT},
	}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatalf("Turn with AllowProvider: %v", err)
	}
	s.Native = out.bound
	wantPath := SavedTranscript(sharedDir, s.Native).Path
	if got := a.Transcript(s).Path; got != wantPath {
		t.Fatalf("Transcript path = %q, want %q", got, wantPath)
	}
	files, err := a.Ledger(ctx(t))
	if err != nil || len(files) != 1 || files[0].Path != wantPath {
		t.Fatalf("Ledger = %v, %v; want [%s]", files, err, wantPath)
	}
	idleMu.Lock()
	gotIdle := idleCalls
	idleMu.Unlock()
	if gotIdle != 1 {
		t.Fatalf("OnIdle calls = %d, want 1", gotIdle)
	}
	if !a.StopIfIdle() {
		t.Fatal("StopIfIdle returned false for idle agent")
	}
	if a.cur.Load() != nil {
		t.Fatal("StopIfIdle left process running")
	}
}

func TestStopIfIdleRefusesActiveTurn(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "go")
	a := fake(t, fakeacp.Options{Dir: t.TempDir()})
	out := &output{}
	errc := make(chan error, 1)
	go func() {
		errc <- a.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "gate " + gate}, out)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		out.mu.Lock()
		hasLive := len(out.live) > 0
		out.mu.Unlock()
		if hasLive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for turn to start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.StopIfIdle() {
		t.Fatal("StopIfIdle stopped an agent with a turn in flight")
	}
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("turn: %v", err)
	}
	if !a.StopIfIdle() {
		t.Fatal("StopIfIdle returned false after turn finished")
	}
}

func TestBusyEnterActivityAndRecordingAccount(t *testing.T) {
	sharedDir := t.TempDir()
	b, _ := json.Marshal(fakeacp.Options{Dir: t.TempDir()})
	a, err := New(ctx(t), Config{
		Name:          "Fake",
		Lazy:          true,
		Command:       acp.Command{Path: os.Args[0], Env: fakeChildEnv(fakeEnv + "=" + string(b))},
		Dir:           t.TempDir(),
		TranscriptDir: sharedDir,
		AccountID:     "acct-test-id",
		AllowProvider: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var idleCount atomic.Int32
	a.OnIdle = func() { idleCount.Add(1) }

	if a.Busy() {
		t.Fatal("fresh lazy agent reported Busy")
	}
	done := a.EnterActivity()
	if !a.Busy() {
		t.Fatal("agent did not report Busy during EnterActivity")
	}
	if _, err := a.Process(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if a.StopIfIdle() {
		t.Fatal("StopIfIdle killed process during EnterActivity")
	}
	done()
	if a.Busy() {
		t.Fatal("agent stayed Busy after EnterActivity release")
	}
	if idleCount.Load() != 1 {
		t.Fatalf("OnIdle calls = %d, want 1", idleCount.Load())
	}

	// Recording carries AccountID; legacy recording without field returns "".
	out := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Provider: &app.Provider{ID: "acct-test-id", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	owner, exists := RecordingAccount(SavedTranscript(sharedDir, out.bound).Path)
	if !exists || owner != "acct-test-id" {
		t.Fatalf("RecordingAccount = (%q, %v), want (acct-test-id, true)", owner, exists)
	}
	legacy := filepath.Join(t.TempDir(), "legacy.jsonl")
	if err := os.WriteFile(legacy, []byte(`{"id":"1","kind":"user","text":"hi"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	owner, exists = RecordingAccount(legacy)
	if !exists || owner != "" {
		t.Fatalf("legacy RecordingAccount = (%q, %v), want ('', true)", owner, exists)
	}
}

// A turn that arrives while the idle program is still ending waits for it,
// rather than attaching to a program on its way out.
func TestATurnWaitsForAnEndingProgram(t *testing.T) {
	a := fake(t, fakeacp.Options{Dir: t.TempDir()})
	stopped := make(chan struct{})
	a.mu.Lock()
	a.closing = stopped
	a.mu.Unlock()

	gone, cancel := context.WithCancel(ctx(t))
	cancel()
	if _, err := a.process(gone); !errors.Is(err, context.Canceled) {
		t.Fatalf("process while the last program ends = %v, want canceled", err)
	}

	errc := make(chan error, 1)
	go func() {
		errc <- a.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "hello"}, &output{})
	}()
	select {
	case err := <-errc:
		t.Fatalf("turn did not wait for the ending program: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	a.mu.Lock()
	a.closing = nil
	a.mu.Unlock()
	close(stopped)
	if err := <-errc; err != nil {
		t.Fatalf("turn after the program ended: %v", err)
	}
	if !a.StopIfIdle() {
		t.Fatal("StopIfIdle returned false after the turn")
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "v2", Cwd: t.TempDir()}, app.Prompt{Text: "again"}, &output{}); err != nil {
		t.Fatalf("turn after StopIfIdle: %v", err)
	}
}
