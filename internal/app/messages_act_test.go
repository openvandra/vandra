package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestStartOnAnotherNodeKeepsItsStartersBounds(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	dir := realDir(t.TempDir())
	got := one.call(sidA, "session_create", map[string]any{"prompt": "over there", "node": "two", "cwd": dir, "wait_seconds": 4})
	if got["status"] != "replied" || !strings.Contains(got["reply"].(string), "over there") {
		t.Fatalf("start: %v", got)
	}
	child := got["session"].(string)
	p, err := uri.Parse(child)
	if err != nil {
		t.Fatal(err)
	}
	cid := p.Session.String()
	if s := two.session(cid); s.GetParent() != "" || s.GetDepth() != 1 || s.GetCwd() != dir || s.GetPermission() != "ask" {
		t.Fatalf("started: %v", s)
	}
	if got := one.call(sidA, "session_update", map[string]any{"session": child, "title": "Reviewer"}); got["title"] != "Reviewer" || two.session(cid).GetTitle() != "Reviewer" {
		t.Fatalf("update: %v", got)
	}
	if got := one.call(sidA, "turn_cancel", map[string]any{"session": child}); got["previous_status"] != "idle" {
		t.Fatalf("stop: %v", got)
	}
	for _, tc := range []struct {
		from, call, want string
	}{
		// No riskier there than the starter is here.
		{sidA, `call session_create {"prompt":"go","node":"two","cwd":` + strconv.Quote(dir) + `,"permission":"full"}`, "refused (forbidden)"},
		{sidA, `call session_create {"prompt":"go","node":"two","child":true}`, "refused (unsupported)"},
		{sidA, `call session_create {"prompt":"go","node":"three"}`, "there are this Node, two"},
	} {
		one.send(tc.from, tc.call)
		one.waitIdle(tc.from)
		if said := one.said(tc.from); !strings.Contains(said, tc.want) {
			t.Fatalf("%s said %q, want %q", tc.call, said, tc.want)
		}
	}
	// Its starter renames, stops and archives it, nothing more, unless
	// the user lets it.
	for _, call := range []string{
		fmt.Sprintf(`call session_update {"session":%q,"permission":"full"}`, child),
		fmt.Sprintf(`call session_update {"session":%q,"title":"Again","model":"other"}`, child),
	} {
		if _, said := one.consent(sidA, call, consentDeny); !strings.Contains(said, "refused (declined)") {
			t.Fatalf("%s: A said %q", call, said)
		}
	}
	// Not another session's child, though on the same Node as its
	// starter, unless the user lets it there.
	for _, call := range []string{
		fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, child),
		fmt.Sprintf(`call turn_cancel {"session":%q}`, child),
	} {
		if _, said := one.consent(sidB, call, consentDeny); !strings.Contains(said, "refused (declined)") {
			t.Fatalf("B said %q", said)
		}
	}
	if s := two.session(cid); s.GetTitle() != "Reviewer" || s.GetPermission() != "ask" {
		t.Fatalf("changed: %v", s)
	}
	// Nor a session there that it did not start: allowed, it is changed.
	r, said := one.consent(sidA, fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, two.app.sessionURI(sidB)), consentAllow)
	if !strings.Contains(r.GetPermission().GetTitle(), `change "title b" (`) || !strings.Contains(r.GetPermission().GetTitle(), "on two)") {
		t.Fatalf("asked %q", r.GetPermission().GetTitle())
	}
	if !strings.Contains(said, `"title":"Mine"`) || two.session(sidB).GetTitle() != "Mine" {
		t.Fatalf("A said %q", said)
	}
	// What it starts there is its own: its starter gains nothing over it,
	// nor archives it along with the session it started.
	grandchild := two.call(cid, "session_create", map[string]any{"prompt": "go", "wait_seconds": 4})["session"].(string)
	for _, call := range []string{
		fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, grandchild),
		fmt.Sprintf(`call turn_cancel {"session":%q}`, grandchild),
		fmt.Sprintf(`call session_archive {"session":%q}`, grandchild),
		fmt.Sprintf(`call session_archive {"session":%q}`, child),
		fmt.Sprintf(`call session_archive {"session":%q,"cascade":true}`, child),
	} {
		if _, said := one.consent(sidA, call, consentDeny); !strings.Contains(said, "refused (declined)") {
			t.Fatalf("%s: A said %q", call, said)
		}
	}
	if got := two.call(cid, "session_archive", map[string]any{"session": grandchild}); got["status"] != "archived" {
		t.Fatalf("child archive: %v", got)
	}
	if got := one.call(sidA, "session_archive", map[string]any{"session": child}); got["status"] != "archived" || !two.session(cid).Unlisted {
		t.Fatalf("archive: %v", got)
	}
}

func TestANodeActsOnlyForItsOwnSessions(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	cl, err := oneNodes.Client(one.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	// One claims a session of Node two's asks, at the riskiest level.
	b, _ := proto.Marshal(&apppb.SessionAct{Caller: two.app.sessionURI(sidA), Limit: apppb.PermissionRisk_PERMISSION_RISK_FULL, Agent: "gate", Approved: true,
		Tool: "session_update", Args: []byte(fmt.Sprintf(`{"session":%q,"permission":"full"}`, two.app.sessionURI(sidA)))})
	_, err = cl.Query(one.ctx, actQuery, b)
	var fail *state.Failure
	if !errors.As(err, &fail) || fail.Code != "forbidden" {
		t.Fatalf("forged: %v", err)
	}
	if two.session(sidA).GetPermission() != "ask" {
		t.Fatal("forged act changed a session")
	}
}

func TestStartAnswersThroughAnotherNodesAgent(t *testing.T) {
	one, _, _, twoNodes := bridgeNodes(t)
	for _, tc := range []struct{ via, want string }{
		{`{"node":"two","agent":"plain"}`, "no agent plain there answers for another; there are gate"},
		// two's Account is not one gate can answer with.
		{`{"node":"two","agent":"gate","provider":"Account"}`, "no provider Account for gate there; there are Relay"},
		{`{"node":"three","agent":"gate"}`, "no Node three"},
	} {
		one.send(sidA, `call session_create {"prompt":"go","via":`+tc.via+`}`)
		one.waitIdle(sidA)
		if said := one.said(sidA); !strings.Contains(said, tc.want) {
			t.Fatalf("%s: A said %q", tc.via, said)
		}
	}
	one.send(sidA, `call session_create {"prompt":"go","provider":"Relay","via":{"agent":"gate"}}`)
	one.waitIdle(sidA)
	if said := one.said(sidA); !strings.Contains(said, "provider or via, not both") {
		t.Fatalf("A said %q", said)
	}
	got := one.call(sidA, "session_create", map[string]any{"prompt": "go", "via": map[string]any{"node": "two", "agent": "Gate", "provider": "relay"}, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bridge, _ := bridgeTo(t, one, twoNodes.self, "gate", relay)
	if s := one.session(p.Session.String()); s.GetProvider() != bridge {
		t.Fatalf("provider %q, want the bridge %q", s.GetProvider(), bridge)
	}
}

// A level an agent has not is refused with those it has, so the model
// tries one of them rather than guessing again.
func TestALevelNotTheAgentsIsRefusedWithItsLevels(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidA, `call session_create {"prompt":"go","permission":"workspace-write"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, `no permission level "workspace-write"`) || !strings.Contains(said, "ask, full") {
		t.Fatalf("said %q", said)
	}
}

func TestAStartedSessionTakesTheLevelNearestItsStarters(t *testing.T) {
	agent := levelled{levels: []*apppb.PermissionLevel{{Id: "edit", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT}, {Id: "read", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY}, {Id: "full", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL}}}
	for limit, want := range map[apppb.PermissionRisk]string{
		apppb.PermissionRisk_PERMISSION_RISK_FULL:        "full",
		apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT:   "edit",
		apppb.PermissionRisk_PERMISSION_RISK_ASK:         "read",
		apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED: "read",
	} {
		if got := startLevel(agent, limit); got != want {
			t.Fatalf("a starter at %v started its session at %q", limit, got)
		}
	}
}

// levelled is an agent with only levels.
type levelled struct {
	Agent
	levels []*apppb.PermissionLevel
}

func (l levelled) Permissions() []*apppb.PermissionLevel { return l.levels }

func TestAStartersRightEndsWithALocalParent(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	dir := realDir(t.TempDir())
	child := one.call(sidA, "session_create", map[string]any{"prompt": "over there", "node": "two", "cwd": dir, "wait_seconds": 4})["session"].(string)
	p, err := uri.Parse(child)
	if err != nil {
		t.Fatal(err)
	}
	cid := p.Session.String()
	starter := func() bool {
		t.Helper()
		_, ok, err := two.srv.Get(two.ctx, sessionEdges, starterKey(cid))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	renames := func() bool {
		t.Helper()
		return one.call(sidA, "session_update", map[string]any{"session": child, "title": "Same"})["title"] == "Same"
	}
	if !starter() || !renames() {
		t.Fatal("the starter cannot rename what it started")
	}
	// A move that fails leaves the right where it was.
	grandchild := two.call(cid, "session_create", map[string]any{"prompt": "go", "wait_seconds": 4})["session"].(string)
	if err := two.do("session.update", &apppb.UpdateSession{SessionId: cid, Parent: proto.String(grandchild)}); err == nil {
		t.Fatal("a session moved under its own child")
	}
	if !starter() || !renames() {
		t.Fatal("a failed move took the right away")
	}
	if got := two.call(cid, "session_archive", map[string]any{"session": grandchild}); got["status"] != "archived" {
		t.Fatalf("grandchild archive: %v", got)
	}
	// Under a parent here, and again free of it, the starter must ask.
	denied := func(when string) {
		t.Helper()
		title := two.session(cid).GetTitle()
		for _, call := range []string{
			fmt.Sprintf(`call session_update {"session":%q,"title":"Taken"}`, child),
			fmt.Sprintf(`call turn_cancel {"session":%q}`, child),
			fmt.Sprintf(`call session_archive {"session":%q}`, child),
		} {
			if _, said := one.consent(sidA, call, consentDeny); !strings.Contains(said, "refused (declined)") {
				t.Fatalf("%s: %s: A said %q", when, call, said)
			}
		}
		if s := two.session(cid); s.GetTitle() != title || s.Unlisted {
			t.Fatalf("%s: changed: %v", when, s)
		}
	}
	two.must("session.update", &apppb.UpdateSession{SessionId: cid, Parent: proto.String(two.app.sessionURI(sidB))})
	if starter() {
		t.Fatal("the right outlived the move under a parent")
	}
	denied("attached")
	two.must("session.update", &apppb.UpdateSession{SessionId: cid, Parent: proto.String("")})
	if two.session(cid).GetParent() != "" || starter() {
		t.Fatal("the right came back")
	}
	denied("detached")
}

// A private session's starts keep its Exit privacy: on this Node, child or
// not; on another Node, which would not know to keep it, they are refused.
func TestStartKeepsTheStartersExitPrivacy(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	dir := realDir(t.TempDir())
	plain := one.call(sidA, "session_create", map[string]any{"prompt": "open", "child": false, "wait_seconds": 4})
	p, err := uri.Parse(plain["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if got := one.session(p.Session.String()).GetExitPrivacy(); got != "" {
		t.Fatalf("plain start private: %q", got)
	}
	if err := one.app.srv.Update(one.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		s.ExitPrivacy = "sealed"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	for _, child := range []bool{false, true} {
		got := one.call(sidA, "session_create", map[string]any{"prompt": "private", "child": child, "wait_seconds": 4})
		p, err := uri.Parse(got["session"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if privacy := one.session(p.Session.String()).GetExitPrivacy(); privacy != "sealed" {
			t.Fatalf("child %t: privacy %q", child, privacy)
		}
	}
	before := len(two.rows(sessions))
	one.send(sidA, `call session_create {"prompt":"over there","node":"two","cwd":"`+dir+`","wait_seconds":4}`)
	one.waitIdle(sidA)
	if said := one.said(sidA); !strings.Contains(said, "refused (unsupported)") || len(two.rows(sessions)) != before {
		t.Fatalf("remote start of a private session: %q", said)
	}
}
