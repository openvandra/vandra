package app

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestStartMakesAChildAndAsksIt(t *testing.T) {
	f, _ := newMessagingFixture(t)
	got := f.call(sidA, "session_create", map[string]any{"prompt": "review the diff\nplease", "wait_seconds": 4})
	if got["status"] != "replied" || !strings.Contains(got["reply"].(string), "review the diff") {
		t.Fatalf("start: %v", got)
	}
	child, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	s := f.session(child.Session.String())
	if s.GetParent() != f.app.sessionURI(sidA) || s.GetDepth() != 1 || s.GetTitle() != "review the diff" || s.GetPermission() != "ask" {
		t.Fatalf("child: %v", s)
	}
}

func TestAStartedSessionIsNamedShortAndWhole(t *testing.T) {
	if got := titleOf(" Board load ", "You are working in a worktree"); got != "Board load" {
		t.Fatalf("named %q", got)
	}
	long := strings.Repeat("修", 100) + "\nmore"
	if got := titleOf("", long); !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxPastTitle || !strings.HasSuffix(got, "修…") {
		t.Fatalf("cut to %q", got)
	}
}

func TestAStartedSessionIsNoRiskierThanItsStarter(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidA, `call session_create {"prompt":"go","permission":"full"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (forbidden)") {
		t.Fatalf("A said %q", said)
	}
	if len(f.rows(sessions)) != 2 {
		t.Fatalf("a session was made: %v", f.rows(sessions))
	}
}

func TestAgentStartsAtAnyDepth(t *testing.T) {
	f, _ := newMessagingFixture(t)
	id := sidA
	for range 5 {
		got := f.call(id, "session_create", map[string]any{"parent": f.app.sessionURI(id), "prompt": "go", "wait_seconds": 4})
		child, err := uri.Parse(got["session"].(string))
		if err != nil {
			t.Fatal(err)
		}
		id = child.Session.String()
	}
	f.send(id, `call session_create {"prompt":"go","permission":"full"}`)
	f.waitIdle(id)
	if said := f.said(id); !strings.Contains(said, "refused (forbidden)") {
		t.Fatalf("deep starter said %q", said)
	}
}

func TestStopOnlyWhatYouStarted(t *testing.T) {
	f, c := newMessagingFixture(t)
	got := f.call(sidA, "session_create", map[string]any{"prompt": "hold", "wait_seconds": 0})
	child := got["session"].(string)
	p, _ := uri.Parse(child)
	for f.session(p.Session.String()).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	if w := f.session(sidA).GetAsks(); len(w) != 1 || !w[0].GetStarted() || w[0].GetTarget().GetUri() != child || w[0].GetCall() != "call-1" {
		t.Fatalf("A awaits %v", w)
	}
	// Another session cannot stop it, unless the user lets it.
	if _, said := f.consent(sidB, `call turn_cancel {"session":"`+child+`"}`, consentDeny); !strings.Contains(said, "refused (declined)") {
		t.Fatalf("B said %q", said)
	}
	if f.session(p.Session.String()).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatal("a declined stop stopped it")
	}
	stopped := f.call(sidA, "turn_cancel", map[string]any{"session": child})
	if stopped["previous_status"] != "working" {
		t.Fatalf("stop: %v", stopped)
	}
	f.waitIdle(p.Session.String())
	if st := f.session(p.Session.String()).GetLastTurn().GetStatus(); st != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatalf("child ended %v", st)
	}
	// Its ask is settled as failed, starting no turn of A.
	turns := f.session(sidA).GetTurns()
	for {
		var ask *apppb.Message
		for _, m := range f.messages() {
			if m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK {
				ask = m
			}
		}
		if ask.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_FAILED {
			if !strings.Contains(ask.GetError(), "stopped") {
				t.Fatalf("ask: %v", ask)
			}
			break
		}
		if f.ctx.Err() != nil {
			t.Fatalf("ask stays %v", ask)
		}
	}
	f.waitIdle(sidA)
	if f.session(sidA).GetTurns() != turns {
		t.Fatal("a failed ask started a turn")
	}
	_ = c
}

func TestAStartedSessionOfItsOwnIsStoppedOnlyAsTheUserLets(t *testing.T) {
	f, _ := newMessagingFixture(t)
	got := f.call(sidA, "session_create", map[string]any{"prompt": "go", "child": false, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	s := f.session(p.Session.String())
	// An independent start still records its depth.
	if s.GetParent() != "" || s.GetDepth() != 1 {
		t.Fatalf("started: %v", s)
	}
	if _, said := f.consent(sidA, `call turn_cancel {"session":"`+got["session"].(string)+`"}`, consentAllow); !strings.Contains(said, `"previous_status":"idle"`) {
		t.Fatalf("A said %q", said)
	}
}

func TestStartFromCopiesASessionOnThisNode(t *testing.T) {
	f, _ := newMessagingFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidB)
		if err != nil {
			return err
		}
		s.Native = "native-b"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	b := f.app.sessionURI(sidB)
	got := f.call(sidA, "session_create", map[string]any{"prompt": "carry on", "copy": b, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetForkFrom() != "native-b" || s.GetCwd() != f.session(sidB).GetCwd() || s.GetParent() != f.app.sessionURI(sidA) {
		t.Fatalf("copy: %v", s)
	}
	for _, tc := range []struct{ args, want string }{
		{`{"prompt":"go","copy":"` + b + `","cwd":"/tmp"}`, "omit cwd"},
		{`{"prompt":"go","copy":"` + strings.Replace(b, "/nodes/", "/nodes/c", 1)[:len(b)-len(sidB)-len("/sessions/")] + `/sessions/` + sidB + `"}`, "refused (unsupported)"},
	} {
		f.send(sidA, "call session_create "+tc.args)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, tc.want) {
			t.Fatalf("A said %q, want %q", said, tc.want)
		}
	}
}

func TestStartNamesAProvider(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.send(sidA, `call session_create {"prompt":"go","provider":"Relay"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "no providers") {
		t.Fatalf("A said %q", said)
	}
	f.must("provider.save", endpoint("relay-model"))
	f.send(sidA, `call session_create {"prompt":"go","provider":"Elsewhere"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "there are Relay") {
		t.Fatalf("A said %q", said)
	}
	got := f.call(sidA, "session_create", map[string]any{"prompt": "go", "provider": "relay", "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != pid || s.GetModel() != "relay-model" {
		t.Fatalf("provider: %v", s)
	}
	// The next takes the model last chosen through it.
	f.must("session.update", &apppb.UpdateSession{SessionId: p.Session.String(), Provider: proto.String(pid), Model: proto.String("chosen-model"), Effort: proto.String("")})
	got = f.call(sidA, "session_create", map[string]any{"prompt": "go", "provider": "relay", "wait_seconds": 4})
	if p, err = uri.Parse(got["session"].(string)); err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetModel() != "chosen-model" {
		t.Fatalf("model %q", s.GetModel())
	}
}

func TestStartTakesTheAgentAStartTagNames(t *testing.T) {
	f, _ := newMessagingFixture(t)
	network, node := f.app.self()
	agent := uri.URI{Kind: uri.KindAgent, Network: uri.Network(network), Node: uri.ID(node), Agent: "gate"}.String()
	got := f.call(sidA, "session_create", map[string]any{"prompt": "go", "agent": agent, "wait_seconds": 4})
	child, err := uri.Parse(got["session"].(string))
	if err != nil || f.session(child.Session.String()).GetAgent() != "gate" {
		t.Fatalf("start: %v", got)
	}
	parts := refs.Parse(got["ref"].(string))
	if len(parts) != 1 || parts[0].Tag == nil || parts[0].Tag.URI != child || parts[0].Tag.Attrs["title"] != "go" {
		t.Fatalf("ref %q", got["ref"])
	}
	// The uri names the Node: another, or another Network's, is refused.
	other := uri.URI{Kind: uri.KindAgent, Network: uri.Network{1}, Node: uri.ID(node), Agent: "gate"}.String()
	for args, want := range map[string]string{
		`{"prompt":"go","agent":"` + agent + `","node":"this Node"}`: "omit node",
		`{"prompt":"go","agent":"` + other + `"}`:                    "another Network",
		`{"prompt":"go","agent":"` + got["session"].(string) + `"}`:  "names no agent",
	} {
		f.send(sidA, "call session_create "+args)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, want) {
			t.Errorf("%s: A said %q, want %q", args, said, want)
		}
	}
	if n := len(f.rows(sessions)); n != 3 {
		t.Fatalf("%d sessions", n)
	}
}

func TestAStartedSessionRunsAsItsStarterDoes(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("relay-model"))
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(pid), Model: proto.String("chosen-model"), Effort: proto.String("")})
	start := func(args map[string]any) *apppb.Session {
		t.Helper()
		args["prompt"], args["wait_seconds"] = "go", 4
		got := f.call(sidA, "session_create", args)
		p, err := uri.Parse(got["session"].(string))
		if err != nil {
			t.Fatal(err)
		}
		return f.session(p.Session.String())
	}
	if s := start(map[string]any{}); s.GetProvider() != pid || s.GetModel() != "chosen-model" {
		t.Fatalf("not as its starter: %v", s)
	}
	if s := start(map[string]any{"model": "other-model"}); s.GetProvider() != pid || s.GetModel() != "other-model" {
		t.Fatalf("named model: %v", s)
	}
	if s := start(map[string]any{"provider": "own"}); s.GetProvider() != "" {
		t.Fatalf("own sign-in: %v", s)
	}
}

func TestASignedOutAgentStartsThroughItsLastProvider(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("relay-model"))
	start := func(args map[string]any) *apppb.Session {
		t.Helper()
		args["prompt"], args["wait_seconds"] = "go", 4
		got := f.call(sidA, "session_create", args)
		p, err := uri.Parse(got["session"].(string))
		if err != nil {
			t.Fatal(err)
		}
		return f.session(p.Session.String())
	}
	// Through the provider once, then back on its own sign-in.
	through := start(map[string]any{"provider": "relay"})
	if s := start(map[string]any{}); s.GetProvider() != "" {
		t.Fatalf("a signed-in agent's own sign-in was stood in for: %v", s)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return saveState(tx, through.GetAgent(), apppb.AgentState_AGENT_STATE_SIGNED_OUT, "")
	}); err != nil {
		t.Fatal(err)
	}
	if s := start(map[string]any{}); s.GetProvider() != pid || s.GetModel() != "relay-model" {
		t.Fatalf("not through its last provider: %v", s)
	}
	if s := start(map[string]any{"provider": "own"}); s.GetProvider() != "" {
		t.Fatalf("own sign-in, named: %v", s)
	}
}
