package agyacp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

// These tests run agy as a fake ACP agent: the test binary, with fakeEnv
// set. With pluginEnv set the test binary is the plugin a Node runs.
const (
	fakeEnv   = "VANDRA_FAKE_AGY"
	pluginEnv = "VANDRA_AGY_PLUGIN"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) != "" && len(os.Args) == 5 && strings.Join(os.Args[1:], " ") == "conversations list --limit 0" {
		_, _ = os.Stdout.WriteString("No saved conversations found.\n")
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "agent-hold" {
		if err := agentprocess.RunHolder(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "acp-mcp" {
		if err := acpagent.BridgeMCP(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if maybeRunFakeHelpers() {
		return
	}
	if o := os.Getenv(fakeEnv); o != "" && os.Getenv(pluginEnv) == "" {
		appendStartLog()
		if marker := os.Getenv("VANDRA_ACP_START_MARKER"); marker != "" {
			_ = os.WriteFile(marker, []byte("started"), 0o600)
		}
		var opts fakeacp.Options
		_ = json.Unmarshal([]byte(o), &opts)
		if os.Getenv("VANDRA_FAKE_HOME_STATE") != "" {
			opts.Dir = filepath.Join(os.Getenv("HOME"), ".fakeacp")
			_ = os.MkdirAll(opts.Dir, 0o700)
		}
		if fakeacp.Serve(os.Stdin, os.Stdout, opts) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if home := os.Getenv(pluginEnv); home != "" {
		env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return len(kv) > len(pluginEnv) && kv[:len(pluginEnv)+1] == pluginEnv+"=" })
		err := agentplugin.Serve(func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
			return New(ctx, Config{Path: os.Args[0], Dir: init.Dir, Version: "1.2.3", Home: home, Env: env})
		}, os.Stdin, os.Stdout)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// agyVersion is the agy the tests' plugins say they run.
const agyVersion = "1.0.0"

var googleTier = json.RawMessage(`{"name":"Google AI Pro","id":"g1-pro-tier","upgradeUri":"https://example.invalid/upgrade"}`)

func fakeOptions(t *testing.T, tier json.RawMessage) fakeacp.Options {
	return fakeacp.Options{
		Dir: t.TempDir(), Tier: tier,
		Modes:  []string{"default", "accept-edits", "auto", "plan"},
		Models: []string{"gemini-a", "gemini-b"},
		Meta:   json.RawMessage(`{"antigravity":{"tier":true}}`),
	}
}

func start(t *testing.T, o fakeacp.Options, settings string, env ...string) *Agent {
	t.Helper()
	return startIn(t, t.TempDir(), o, settings, env...)
}

// startIn is start with the plugin's directory dir.
func startIn(t *testing.T, dir string, o fakeacp.Options, settings string, env ...string) *Agent {
	t.Helper()
	home := t.TempDir()
	if settings != "" {
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(o)
	a, err := New(ctx(t), Config{Path: os.Args[0], Dir: dir, Version: "1.2.3", AgyVersion: agyVersion, Home: home,
		Env: append(append(os.Environ(), fakeEnv+"="+string(b)), env...)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestRestrictionsFollowHowAgySignsIn(t *testing.T) {
	person := []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_AGENT, apppb.AgentUse_AGENT_USE_SCHEDULED}
	for _, tc := range []struct {
		name     string
		settings string
		env      []string
		tier     json.RawMessage
		label    string
		allowed  []apppb.AgentUse // nil with restricted false is every use
		restrict bool
	}{
		{"google account", "", nil, googleTier, "Google AI Pro", person, true},
		{"google before any session", `{}`, nil, nil, "Google account", person, true},
		{"enterprise", "", nil, json.RawMessage(`{"name":"Gemini Enterprise","id":"enterprise-tier"}`), "Gemini Enterprise", nil, false},
		{"api key", `{"modelProvider":"gemini"}`, []string{"GEMINI_API_KEY=k"}, googleTier, "Gemini API key", nil, false},
		{"agent platform", `{"gcp":{"project":"p"}}`, nil, nil, "Gemini Enterprise Agent Platform", nil, false},
		{"api key provider without a key", `{"modelProvider":"gemini"}`, nil, nil, "Unknown sign-in", nil, true},
		{"unknown provider", `{"modelProvider":"other"}`, nil, nil, "Unknown sign-in", nil, true},
		{"unreadable settings", `{not json`, nil, nil, "Unknown sign-in", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			if !slices.ContainsFunc(env, func(kv string) bool { return kv == "GEMINI_API_KEY=k" }) {
				// The environment the tests run in may set one.
				env = append(env, "GEMINI_API_KEY=")
			}
			a := start(t, fakeOptions(t, tc.tier), tc.settings, env...)
			a.defaultRT.keySet = slices.Contains(tc.env, "GEMINI_API_KEY=k")
			// The tier is known once a session has said it.
			if err := a.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "hi"}, &output{}); err != nil {
				t.Fatal(err)
			}
			account, r, _ := a.Account(ctx(t))
			if account.GetLabel() != tc.label || r.GetRestricted() != tc.restrict || !slices.Equal(r.GetAllowed(), tc.allowed) {
				t.Fatalf("account %q, restrictions %v", account.GetLabel(), r)
			}
		})
	}
}

func TestATierKeptFromBeforeNeverLiftsRestrictions(t *testing.T) {
	// agy said Enterprise once; it has since been signed in with a
	// personal Google account, and its sessions say no tier.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keptFile), []byte(`{"tier":{"id":"enterprise-tier","name":"Gemini Enterprise"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := startIn(t, dir, fakeOptions(t, nil), "", "GEMINI_API_KEY=")
	person := []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_AGENT, apppb.AgentUse_AGENT_USE_SCHEDULED}
	if _, r, _ := a.Account(ctx(t)); !r.GetRestricted() || !slices.Equal(r.GetAllowed(), person) {
		t.Fatalf("before any session: restrictions %v", r)
	}
	out := &output{}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	if r := out.restrictions; !r.GetRestricted() || !slices.Equal(r.GetAllowed(), person) {
		t.Fatalf("reported as the turn started: restrictions %v", r)
	}
}

func TestATurnRunsAtItsLevelModelAndEffort(t *testing.T) {
	a := start(t, fakeOptions(t, googleTier), "")
	out := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Permission: "plan", Model: "gemini-b", Effort: "low"}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	if !out.applied || out.account.GetLabel() != "Google AI Pro" || !slices.Equal(out.restrictions.GetAllowed(), []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_AGENT, apppb.AgentUse_AGENT_USE_SCHEDULED}) {
		t.Fatalf("applied %v, account %v, restrictions %v", out.applied, out.account, out.restrictions)
	}
	s.Native = out.bound
	if got := lastReply(t, a, s); got != "Heard: hi [plan gemini-b]" {
		t.Fatalf("replied %q", got)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "v1", Native: out.bound, Permission: "nope"}, app.Prompt{Text: "hi"}, &output{}); err == nil {
		t.Fatal("ran at a level agy has not")
	}
	models, _ := a.Models(ctx(t))
	if len(models) != 3 || models[0].Id != "" || models[2].Id != "gemini-b" || len(models[2].Efforts) != 2 {
		t.Fatalf("models %v", models)
	}
}

// A Node runs agy as a plugin that declares only what agy has.
func TestThePluginDeclaresWhatAgyHas(t *testing.T) {
	b, _ := json.Marshal(fakeOptions(t, googleTier))
	t.Setenv(fakeEnv, string(b))
	t.Setenv(pluginEnv, t.TempDir())
	p, err := agentplugin.Start(ctx(t), "agy", []string{os.Args[0]}, agentplugin.Init{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	for _, c := range []struct {
		typ  reflect.Type
		want bool
	}{
		{reflect.TypeFor[app.Accounted](), true},
		{reflect.TypeFor[app.Modeled](), true},
		{reflect.TypeFor[app.ModelDiscoverer](), true},
		{reflect.TypeFor[app.SessionModelSource](), true},
		{reflect.TypeFor[app.ModelIndependentCompactor](), true},
		{reflect.TypeFor[app.IdleCompactor](), true},
		{reflect.TypeFor[app.Reattacher](), runtime.GOOS != "windows"},
		{reflect.TypeFor[app.Engine](), false},
		{reflect.TypeFor[app.Steerer](), false},
		{reflect.TypeFor[app.Tasking](), false},
	} {
		if p.Declares(c.typ) != c.want {
			t.Errorf("declares %v: %v", c.typ, !c.want)
		}
	}
	if models, err := p.AccountModels(ctx(t), "absent"); err != nil || len(models) != 0 {
		t.Fatalf("absent account: %v %v", models, err)
	}
	if err := p.DiscoverModels(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if models, err := p.Models(ctx(t)); err != nil || len(models) != 3 {
		t.Fatalf("plugin models: %v, %v", models, err)
	}
	// What its account permits reaches the Node with it.
	if account, r, err := p.Account(ctx(t)); err != nil || account.GetLabel() == "" || !r.GetRestricted() || !slices.Equal(r.GetAllowed(), []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_AGENT, apppb.AgentUse_AGENT_USE_SCHEDULED}) {
		t.Fatalf("account %v, restrictions %v, %v", account, r, err)
	}
	if levels := p.Permissions(); len(levels) != 4 || levels[0].GetId() != "plan" || !levels[1].GetDefault() || levels[1].GetId() != "default" {
		t.Fatalf("levels %v", levels)
	}
	out := &output{}
	if err := p.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	if out.bound == "" {
		t.Fatal("not bound")
	}
}

type output struct {
	bound        string
	applied      bool
	account      *apppb.AgentAccount
	restrictions *apppb.AgentRestrictions
}

func (o *output) Live(app.Live) error { return nil }
func (o *output) Ask(ctx context.Context, _ *apppb.Request) (app.Answer, error) {
	return app.Answer{}, nil
}
func (o *output) Bind(native string) error { o.bound = native; return nil }
func (o *output) Submitted()               {}

func (o *output) Applied() error                  { o.applied = true; return nil }
func (o *output) Alive()                          {}
func (o *output) Moved(string) error              { return nil }
func (o *output) Commands([]*apppb.Command) error { return nil }
func (o *output) Account(a *apppb.AgentAccount, r *apppb.AgentRestrictions) error {
	o.account, o.restrictions = a, r
	return nil
}
func (o *output) Limits([]*apppb.LimitWindow) error                             { return nil }
func (o *output) Call(context.Context, string, json.RawMessage) (string, error) { return "", nil }

func lastReply(t *testing.T, a *Agent, s app.SessionRef) string {
	t.Helper()
	b, err := os.ReadFile(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	reply := ""
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		items, err := a.Project([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if m := it.GetAgent(); m != nil {
				reply = m.GetText()
			}
		}
	}
	return reply
}

func TestOpenAndDiscoveryDoNotStartAgy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("VANDRA_ACP_START_MARKER", marker)
	b, _ := json.Marshal(fakeOptions(t, googleTier))
	t.Setenv(fakeEnv, string(b))
	a, err := Open("1.2.3")(ctx(t), agentplugin.Init{Dir: t.TempDir(), Program: os.Args[0]})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.(*Agent).Close)
	if _, _, err := a.(*Agent).Account(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.(*Agent).Models(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.History(ctx(t), 20); err != nil {
		t.Fatal(err)
	}
	a.Transcript(app.SessionRef{ID: "foreign", Native: "terminal-session"})
	if err := a.Turn(ctx(t), app.SessionRef{ID: "foreign", Native: "terminal-session"}, app.Prompt{Text: "hi"}, &output{}); err == nil {
		t.Fatal("resumed a foreign session")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("discovery started agy: %v", err)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "own", Cwd: t.TempDir()}, app.Prompt{Text: "hi"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("turn did not start agy: %v", err)
	}
}

func TestPersonalAccountAllowsAutomationButRefusesProxyingAndGuests(t *testing.T) {
	a := start(t, fakeOptions(t, googleTier), "", "GEMINI_API_KEY=")
	a.defaultRT.keySet = false
	_, restrictions, err := a.Account(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		use     apppb.AgentUse
		allowed bool
	}{
		{apppb.AgentUse_AGENT_USE_PERSON, true},
		{apppb.AgentUse_AGENT_USE_AGENT, true},
		{apppb.AgentUse_AGENT_USE_SCHEDULED, true},
		{apppb.AgentUse_AGENT_USE_BRIDGE, false},
		{apppb.AgentUse_AGENT_USE_GUEST, false},
	} {
		allowed := !restrictions.GetRestricted() || slices.Contains(restrictions.GetAllowed(), tc.use)
		if allowed != tc.allowed {
			t.Errorf("%s allowed = %v, want %v", tc.use, allowed, tc.allowed)
		}
	}
}

func TestPickerLearnsModelsAndKeepsThemWithoutStartingAtDiscovery(t *testing.T) {
	dir := t.TempDir()
	a := startIn(t, dir, fakeOptions(t, googleTier), "")
	if models, _ := a.Models(ctx(t)); len(models) != 1 {
		t.Fatalf("models before picker: %v", models)
	}
	if err := a.DiscoverModels(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if models, _ := a.Models(ctx(t)); len(models) != 3 || models[2].GetId() != "gemini-b" {
		t.Fatalf("models after picker: %v", models)
	}
	a.Close()
	// A new plugin can read the catalog even if an explicit refresh fails.
	b, err := New(ctx(t), Config{Path: "/missing/agy", Dir: dir, AgyVersion: agyVersion, Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.DiscoverModels(ctx(t)); err == nil {
		t.Fatal("reported a successful refresh with no executable")
	}
	if models, _ := b.Models(ctx(t)); len(models) != 3 {
		t.Fatalf("kept %v", models)
	}
}

func TestDiscoverModelsLearnsEffortsPerModel(t *testing.T) {
	dir := t.TempDir()
	// Pre-populate a catalog that lent the default's levels to every
	// model, so DiscoverModels must re-probe rather than trust it.
	old := `{"version":"` + agyVersion + `","models":[{"id":"gemini-a","name":"GEMINI-A"},{"id":"orchestrator","name":"ORCHESTRATOR"}],"effort":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]}`
	if err := os.WriteFile(filepath.Join(dir, keptFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "orchestrator", "fixed"}
	o.ModelEfforts = map[string][]string{
		"gemini-a":     {"low", "medium", "high"},
		"orchestrator": {"low", "high"},
		"fixed":        {},
	}
	a := startIn(t, dir, o, "")
	if err := a.DiscoverModels(ctx(t)); err != nil {
		t.Fatal(err)
	}
	models, err := a.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	effortIDs := func(id string) []string {
		for _, m := range models {
			if m.GetId() == id {
				var out []string
				for _, e := range m.GetEfforts() {
					out = append(out, e.GetId())
				}
				return out
			}
		}
		t.Fatalf("missing model %q in %v", id, models)
		return nil
	}
	if got := effortIDs(""); !slices.Equal(got, []string{"low", "medium", "high"}) {
		t.Errorf("default efforts = %v, want [low medium high]", got)
	}
	if got := effortIDs("gemini-a"); !slices.Equal(got, []string{"low", "medium", "high"}) {
		t.Errorf("gemini-a efforts = %v, want [low medium high]", got)
	}
	if got := effortIDs("orchestrator"); !slices.Equal(got, []string{"low", "high"}) {
		t.Errorf("orchestrator efforts = %v, want [low high]", got)
	}
	if got := effortIDs("fixed"); len(got) != 0 {
		t.Errorf("fixed efforts = %v, want empty", got)
	}
}

func TestOnlyAnAPIKeySignInIsSaidToUseAKey(t *testing.T) {
	for _, c := range []struct {
		settings string
		env      []string
		want     bool
	}{
		{`{"modelProvider":"gemini"}`, []string{"GEMINI_API_KEY=k"}, true},
		{`{"modelProvider":"gemini"}`, nil, false},
		{`{}`, []string{"GEMINI_API_KEY=k"}, false},
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(c.settings), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := SignsInWithKey(home, c.env); got != c.want {
			t.Errorf("%s with %v: %v", c.settings, c.env, got)
		}
	}
}

// A model whose probe fails offers no levels rather than the default's,
// and is not probed again, however often the picker opens, until a wait
// doubling with each failure is over.
func TestAModelWhoseProbeFailsWaitsLongerEachTime(t *testing.T) {
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "orchestrator"}
	o.ModelEfforts = map[string][]string{
		"gemini-a":     {"low", "medium", "high"},
		"orchestrator": {"low", "high"},
	}
	o.FailModel = map[string]int{"orchestrator": 2}
	a := start(t, o, "")
	first := time.Now()
	at := first
	a.now = func() time.Time { return at }
	for _, step := range []struct {
		after time.Duration
		want  []string
	}{
		{0, nil}, // fails: a minute's wait
		{30 * time.Second, nil},
		{time.Minute, nil}, // fails again: two minutes' wait
		{2*time.Minute + 59*time.Second, nil},
		{3 * time.Minute, []string{"low", "high"}},
	} {
		at = first.Add(step.after)
		if got := effortsAfterPicker(t, a, "orchestrator"); !slices.Equal(got, step.want) {
			t.Fatalf("%v after the first probe: levels %v, want %v", step.after, got, step.want)
		}
	}
}

// Levels learned from one agy are not trusted for another, which may
// offer others.
func TestAnotherAgyVersionIsProbedAgain(t *testing.T) {
	dir := t.TempDir()
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "orchestrator"}
	o.ModelEfforts = map[string][]string{"gemini-a": {"low", "high"}, "orchestrator": {"low", "high"}}
	old := startIn(t, dir, o, "")
	if got := effortsAfterPicker(t, old, "orchestrator"); !slices.Equal(got, []string{"low", "high"}) {
		t.Fatalf("levels: %v", got)
	}
	old.Close()
	o.ModelEfforts["orchestrator"] = []string{"low", "medium", "high"}
	b, _ := json.Marshal(o)
	upgraded, err := New(ctx(t), Config{Path: os.Args[0], Dir: dir, AgyVersion: "1.1.0", Home: t.TempDir(),
		Env: append(os.Environ(), fakeEnv+"="+string(b))})
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if got := effortsAfterPicker(t, upgraded, "orchestrator"); !slices.Equal(got, []string{"low", "medium", "high"}) {
		t.Fatalf("levels after upgrade: %v", got)
	}
}

func effortsAfterPicker(t *testing.T, a *Agent, model string) []string {
	t.Helper()
	if err := a.DiscoverModels(ctx(t)); err != nil {
		t.Fatal(err)
	}
	models, err := a.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range models {
		if m.GetId() == model {
			var ids []string
			for _, e := range m.GetEfforts() {
				ids = append(ids, e.GetId())
			}
			return ids
		}
	}
	t.Fatalf("no model %q in %v", model, models)
	return nil
}

// A probe that fails slowly waits from when it failed, not from when
// discovery began.
func TestAFailedProbeWaitsFromWhenItFailed(t *testing.T) {
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "orchestrator"}
	o.ModelEfforts = map[string][]string{"gemini-a": {"low"}, "orchestrator": {"low", "high"}}
	o.FailModel = map[string]int{"orchestrator": 1}
	a := start(t, o, "")
	first := time.Now()
	// Discovery begins at first; the probe fails seventy seconds on.
	times := []time.Time{first, first.Add(70 * time.Second)}
	a.now = func() time.Time {
		next := times[0]
		if len(times) > 1 {
			times = times[1:]
		}
		return next
	}
	for _, step := range []struct {
		after time.Duration
		want  []string
	}{
		{0, nil},
		{90 * time.Second, nil},
		{130 * time.Second, []string{"low", "high"}},
	} {
		if step.after > 0 {
			times = []time.Time{first.Add(step.after)}
		}
		if got := effortsAfterPicker(t, a, "orchestrator"); !slices.Equal(got, step.want) {
			t.Fatalf("%v on: levels %v, want %v", step.after, got, step.want)
		}
	}
}

// Discovery cut short stops at once and says so: the models it did not
// probe are not taken to have failed.
func TestDiscoveryCutShortBlamesNoModel(t *testing.T) {
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "slow", "later"}
	o.HangModel = "slow"
	a := start(t, o, "")
	if _, err := a.Process(ctx(t)); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx(t), time.Second)
	defer cancel()
	if err := a.DiscoverModels(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("discovery cut short: %v", err)
	}
	if len(a.defaultRT.waits) != 0 {
		t.Fatalf("waits after discovery was cut short: %v", a.defaultRT.waits)
	}
}

// Each model is chosen by the model option as the agent last offered it,
// and counts as probed only once agy runs it.
func TestAProbeFollowsTheModelOptionAndChecksTheModelRuns(t *testing.T) {
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a", "b", "c", "d"}
	o.ModelEfforts = map[string][]string{"gemini-a": {"low"}, "b": {"low"}, "c": {"high"}, "d": {"medium"}}
	o.SwitchedModelID = "selector"
	o.IgnoreModel = "c"
	a := start(t, o, "")
	if got := effortsAfterPicker(t, a, "d"); !slices.Equal(got, []string{"medium"}) {
		t.Errorf("d, chosen after the option moved: levels %v", got)
	}
	if got := effortsAfterPicker(t, a, "c"); len(got) != 0 {
		t.Errorf("c, never run: levels %v", got)
	}
	if !a.defaultRT.waits.waiting(probeKey{agyVersion, "c"}, a.now()) {
		t.Error("c, never run, is probed again at once")
	}
}

func TestAutoUsesOnlyAnOfferedFallback(t *testing.T) {
	for _, available := range []bool{false, true} {
		opts := fakeOptions(t, googleTier)
		want := "auto"
		if !available {
			opts.Modes = []string{"default", "accept-edits", "plan"}
			want = "accept-edits"
		}
		a := start(t, opts, "")
		ref := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Permission: "auto"}
		out := &output{}
		if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, out); err != nil {
			t.Fatal(err)
		}
		ref.Native = out.bound
		if got := lastReply(t, a, ref); got != "Heard: hi ["+want+" gemini-a]" {
			t.Fatalf("with Auto available %v, replied %q", available, got)
		}
	}
}

// Locate-only installations supply the program path without a version.
func TestLocateOnlyRestartKeepsModelsAndResumes(t *testing.T) {
	for _, effort := range []string{"", "low"} {
		t.Run("effort="+effort, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			o := fakeOptions(t, googleTier)
			o.NoResume = effort != ""
			b, _ := json.Marshal(o)
			marker := filepath.Join(dir, "started")
			cfg := Config{Path: os.Args[0], Dir: dir, Home: home,
				Env: append(os.Environ(), fakeEnv+"="+string(b), "VANDRA_ACP_START_MARKER="+marker)}
			first, err := New(ctx(t), cfg)
			if err != nil {
				t.Fatal(err)
			}
			s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "gemini-b", Effort: effort}
			out := &output{}
			err = first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out)
			first.Close()
			if err != nil || out.bound == "" {
				t.Fatalf("initial turn: %v", err)
			}
			s.Native = out.bound
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			// Another installation must not inherit the saved levels.
			other := cfg
			other.Path = filepath.Join(dir, "different.exe")
			if err := os.WriteFile(other.Path, []byte("other"), 0o700); err != nil {
				t.Fatal(err)
			}
			changed, err := New(ctx(t), other)
			if err != nil {
				t.Fatal(err)
			}
			models, err := changed.Models(ctx(t))
			changed.Close()
			if err != nil || len(models) != 1 || models[0].Id != "" {
				t.Fatalf("models survived an executable change: %v, %v", models, err)
			}
			next, err := New(ctx(t), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			if models, err := next.Models(ctx(t)); err != nil || len(models) != 3 || models[2].Id != s.Model || len(models[2].Efforts) != 2 {
				t.Errorf("lost model or efforts on restart: %v, %v", models, err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("reading the catalog started the agent")
			}
			if err := next.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(o.Dir, "sessions.json"))
			if err != nil {
				t.Fatal(err)
			}
			var kept struct {
				Sessions map[string]struct {
					Model, Effort string
					Turns         [][2]string
				}
			}
			if err := json.Unmarshal(data, &kept); err != nil {
				t.Fatal(err)
			}
			got := kept.Sessions[s.Native]
			want := effort
			if want == "" {
				want = "high"
			}
			if got.Model != s.Model || got.Effort != want || len(got.Turns) != 2 || got.Turns[1][0] != "two" {
				t.Fatalf("wrong resumed session: %+v", got)
			}
		})
	}
}

type trackingOutput struct {
	output
	submitted atomic.Bool
	reset     bool
}

func (o *trackingOutput) EffortReset() { o.reset = true }

func (o *trackingOutput) Submitted() { o.submitted.Store(true) }

type savedFakeSession struct {
	Model, Effort string
	Turns         [][2]string
}

func savedFakeSessions(t *testing.T, dir string) map[string]savedFakeSession {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted struct{ Sessions map[string]savedFakeSession }
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	return persisted.Sessions
}

func TestRestoredModelCheckedBeforeSubmission(t *testing.T) {
	for _, method := range []string{"resume", "load"} {
		for _, tc := range []struct {
			name         string
			models       []string
			effort, want string
			reject       bool
		}{
			{"removed", []string{"gemini-a"}, "low", "low", true},
			{"custom", []string{"gemini-a"}, "low", "low", false},
			{"listed", []string{"gemini-a", "gemini-b"}, "", "high", false},
			{"empty", nil, "", "low", false},
			{"reset pending", nil, "", "low", false},
			{"reset confirmed", []string{"gemini-a", "gemini-b"}, "", "high", false},
			{"unnamed", []string{""}, "", "low", false},
			{"no-effort-option", nil, "", "low", false},
			{"same", nil, "low", "low", false},
			{"different", nil, "high", "high", false},
			{"ignored", nil, "high", "low", true},
			{"unsupported", nil, "high", "low", true},
			{"switch-failed", nil, "", "low", false},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				o := fakeOptions(t, googleTier)
				o.NoResume = method == "load"
				first := startIn(t, dir, o, "")
				s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "gemini-b", Effort: "low"}
				out := &output{}
				if err := first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
					t.Fatal(err)
				}
				s.Native = out.bound
				path := first.Transcript(s).Path
				first.Close()

				s.Effort, o.Models = tc.effort, tc.models
				switch tc.name {
				case "reset pending", "reset confirmed":
					s.ResetEffort = true
				case "custom":
					s.CustomModel = true
				case "ignored":
					o.IgnoreEffort = s.Effort
				case "unsupported", "no-effort-option":
					o.ModelEfforts = map[string][]string{s.Model: {}}
					o.IgnoreEffort = s.Effort
				case "switch-failed":
					o.FailModel = map[string]int{"gemini-a": 1}
				}
				b, _ := json.Marshal(o)
				t.Setenv(fakeEnv, string(b))
				t.Setenv(pluginEnv, t.TempDir())
				p, err := agentplugin.Start(ctx(t), "agy", []string{os.Args[0]}, agentplugin.Init{Dir: dir})
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				if tc.name == "switch-failed" {
					other := s
					other.Model = "gemini-a"
					if err := p.Turn(ctx(t), other, app.Prompt{Text: "refused"}, &output{}); err == nil {
						t.Fatal("the refused model ran")
					}
				}
				for _, text := range []string{"second-prompt", "third-prompt"} {
					next := &trackingOutput{}
					err := p.Turn(ctx(t), s, app.Prompt{Text: text}, next)
					if next.reset != (tc.name == "reset confirmed") {
						t.Errorf("reset confirmation through plugin: %v", next.reset)
					}
					if tc.reject {
						if err == nil || (tc.name == "removed" && (!errors.Is(err, app.ErrModelUnavailable) || next.submitted.Load() || next.applied)) {
							t.Errorf("rejection: %v, submitted=%v applied=%v", err, next.submitted.Load(), next.applied)
						}
					} else if err != nil || !next.submitted.Load() {
						t.Fatalf("cold catalog: %v", err)
					}
				}
				sessions := savedFakeSessions(t, o.Dir)
				want := 3
				if tc.reject {
					want = 1
					if transcript, err := os.ReadFile(path); err != nil || strings.Contains(string(transcript), "-prompt") {
						t.Fatalf("rejected prompt in transcript or unreadable file: %v", err)
					}
				}
				got := sessions[s.Native]
				if tc.name != "listed" && tc.name != "reset confirmed" && len(sessions) != 1 {
					t.Fatalf("unexpected probe: %d sessions", len(sessions))
				}
				if got.Model != s.Model || got.Effort != tc.want || len(got.Turns) != want ||
					(!tc.reject && (got.Turns[1][0] != "second-prompt" || got.Turns[2][0] != "third-prompt")) {
					t.Fatalf("native session: %+v", got)
				}
			})
		}
	}
}

type waitingContext struct {
	context.Context
	waiting chan struct{}
}

func (c waitingContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestExplicitDiscoveryRefreshesCompleteCacheOnce(t *testing.T) {
	dir := t.TempDir()
	o := fakeOptions(t, googleTier)
	o.Models = []string{"gemini-a"}
	first := startIn(t, dir, o, "")
	if err := first.DiscoverModels(ctx(t)); err != nil {
		t.Fatal(err)
	}
	first.Close()
	o.Models = append(o.Models, "gemini-b")
	marker := filepath.Join(dir, "started")
	a := startIn(t, dir, o, "", "VANDRA_ACP_START_MARKER="+marker)
	if list, err := a.Models(ctx(t)); err != nil || len(list) != 2 || list[1].Id != "gemini-a" {
		t.Fatalf("passive read: %v %v", list, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("passive read started the agent")
	}

	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	a.now = func() time.Time {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return time.Now()
	}
	run := ctx(t)
	results := make(chan error, 2)
	go func() { results <- a.DiscoverModels(run) }()
	<-entered
	canceled, cancel := context.WithCancel(run)
	cancel()
	if err := a.DiscoverModels(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled caller: %v", err)
	}
	other := waitingContext{run, make(chan struct{}, 1)}
	go func() { results <- a.DiscoverModels(other) }()
	select {
	case <-other.waiting:
	case <-time.After(2 * time.Second):
		t.Error("second caller did not join the in-flight query")
	}
	close(release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if list, err := a.Models(run); err != nil || len(list) != 3 || list[2].Id != "gemini-b" || calls.Load() != 1 {
		t.Fatalf("after discovery: %v %v, queries=%d", list, err, calls.Load())
	}
	if err := a.DiscoverModels(run); err != nil || calls.Load() != 2 {
		t.Fatalf("later explicit query: %v, queries=%d", err, calls.Load())
	}
}
