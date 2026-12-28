package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestDangerousApprovesToolsOnlyAndRecordsIt(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.update", setPermission(dangerous, 1))
	_, at := f.feed(nil)

	f.must("session.send", send("ask"))
	f.started("ask")
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask", "agent:answer:allow:")
	// The agent ran at its own riskiest level, not one it lacks.
	equal(t, f.agent.levels, "full")
	if a := f.turn(1).GetApproved(); len(a) != 1 || a[0].GetTitle() != "ls" || a[0].GetOption() != "Allow" {
		t.Fatalf("turn's approvals %v", a)
	}
	events, next := f.feed(&at.Cursor)
	var opened []*apppb.RequestOpened
	var closed []*apppb.RequestClosed
	for _, e := range events {
		if o := e.GetRequestOpened(); o != nil {
			opened = append(opened, o)
		}
		if c := e.GetRequestClosed(); c != nil {
			closed = append(closed, c)
		}
	}
	if len(opened) != 1 || !opened[0].GetAutoApproved() || opened[0].GetTitle() != "ls" {
		t.Fatalf("auto-approved request.opened = %v", opened)
	}
	if len(closed) != 1 || !closed[0].GetAutoApproved() || closed[0].GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED {
		t.Fatalf("auto-approved request.closed = %v", closed)
	}
	var audited []*apppb.AuditEvent
	for _, b := range f.rows(audit) {
		e := &apppb.AuditEvent{}
		if err := proto.Unmarshal(b, e); err == nil && e.GetKind() == apppb.AuditKind_AUDIT_KIND_AUTO_APPROVED {
			audited = append(audited, e)
		}
	}
	if len(audited) != 1 || audited[0].GetSession() != sid || audited[0].GetReason() != "Bash" {
		t.Fatalf("audit %v", audited)
	}
	if s := f.session(sid); s.GetPermission() != dangerous || s.GetApplied().GetLevel() != dangerous {
		t.Fatalf("session %v", s)
	}

	// Questions are the user's to answer, Dangerous or not.
	f.must("session.send", send("question"))
	f.started("question")
	r := f.pending()
	if r.GetQuestions() == nil || r.GetAnswer() != nil {
		t.Fatalf("request %v", r)
	}
	f.must("request.answer", answers(r.GetId(), "", reply("db", "SQLite"), reply("extras", "Docs")))
	f.waitIdle(sid)
	events, _ = f.feed(&next.Cursor)
	for _, e := range events {
		if o := e.GetRequestOpened(); o != nil && o.GetAutoApproved() {
			t.Fatalf("user-answered question opened with auto_approved: %v", o)
		}
		if c := e.GetRequestClosed(); c != nil && c.GetAutoApproved() {
			t.Fatalf("user-answered question closed with auto_approved: %v", c)
		}
	}
}

// An agent reaches Dangerous neither by changing its own session nor by
// starting another from one at Dangerous.
func TestDangerousIsNeitherAnAgentsToSetNorInherited(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Permission: proto.String("full"), PermissionRevision: proto.Int64(f.session(sidA).GetPermissionRevision())})
	f.refusedTo(sidA, `call session_update {"permission":"dangerous"}`, "forbidden", sidA)

	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Permission: proto.String(dangerous), PermissionRevision: proto.Int64(f.session(sidA).GetPermissionRevision())})
	got := f.call(sidA, "session_create", map[string]any{"prompt": "go"})
	if s := f.session(sessionOf(t, got)); s.GetPermission() != "full" {
		t.Fatalf("child started at %q", s.GetPermission())
	}
	f.send(sidA, `call session_create {"prompt":"go","permission":"dangerous"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (forbidden)") {
		t.Fatalf("A said %q", said)
	}
	// Nor through a level kept for the agent's starts: the user cannot
	// keep it, and one another Node passes as kept is not taken.
	f.reject("invalid", "node.setStart", &apppb.StartSettings{Auto: true, Choices: []*apppb.StartChoice{{Agent: "gate", Permission: dangerous}}})
	in := startArgs{Kept: &keptChoiceOf{Agent: "gate", Permission: dangerous}}
	if withKept(&in, "gate") || in.Permission != "" {
		t.Fatalf("kept level taken: %q", in.Permission)
	}
}

// A guest's turn never runs at Dangerous, whoever set it.
func TestAGuestsTurnIsNotApprovedItself(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.update", setPermission(dangerous, 1))
	o := &output{a: f.app, id: sid, t: &turn{record: &apppb.Turn{Guest: &apppb.Guest{Name: "guest"}}}}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		got, err := o.approveItself(tx, permission("ls"), false)
		if got != nil {
			t.Fatalf("approved %v", got)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// sessionOf is the id of the session a session_create call returned.
func sessionOf(t *testing.T, got map[string]any) string {
	t.Helper()
	ref, _ := got["session"].(string)
	p, err := uri.Parse(ref)
	if err != nil {
		t.Fatalf("started %v", got)
	}
	return p.Session.String()
}

// A session put at Dangerous approves the tool permission its turn is
// already waiting on; a question waiting stays the user's.
func TestDangerousApprovesWhatIsAlreadyWaiting(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	f.must("session.send", send("ask"))
	f.started("ask")
	f.pending()
	f.must("session.update", setPermission(dangerous, 1))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask", "agent:answer:allow:")
	if a := f.turn(1).GetApproved(); len(a) != 1 || a[0].GetTitle() != "ls" {
		t.Fatalf("turn's approvals %v", a)
	}
	events, _ := f.feed(&at.Cursor)
	var opened *apppb.RequestOpened
	var closed *apppb.RequestClosed
	for _, e := range events {
		if o := e.GetRequestOpened(); o != nil {
			opened = o
		}
		if c := e.GetRequestClosed(); c != nil {
			closed = c
		}
	}
	if opened == nil || opened.GetAutoApproved() {
		t.Fatalf("previously waiting request.opened = %v, want auto_approved=false", opened)
	}
	if closed == nil || !closed.GetAutoApproved() {
		t.Fatalf("previously waiting request.closed = %v, want auto_approved=true", closed)
	}

	f.must("session.update", setPermission("ask", 2))
	f.must("session.send", send("question"))
	f.started("question")
	r := f.pending()
	f.must("session.update", setPermission(dangerous, 3))
	if got := f.pending(); got.GetId() != r.GetId() || got.GetAnswer() != nil {
		t.Fatalf("request %v", got)
	}
	f.must("request.answer", answers(r.GetId(), "", reply("db", "SQLite"), reply("extras", "Docs")))
	f.waitIdle(sid)
}

// Levels run least-risky first: defaultLevel chooses the one marked default,
// and riskiest / startLevel pick the last (strongest) of equal-risk levels.
func TestDefaultAndRiskiestFollowOrderedLevels(t *testing.T) {
	a := levelled{levels: []*apppb.PermissionLevel{
		{Id: "plan", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
		{Id: "default", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK, Default: true},
		{Id: "accept-edits", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
		{Id: "auto", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	}}
	if got := defaultLevel(a); got != "default" {
		t.Errorf("defaultLevel = %q, want default", got)
	}
	if got := risk(a, ""); got != apppb.PermissionRisk_PERMISSION_RISK_ASK {
		t.Errorf("risk(empty) = %v, want ASK", got)
	}
	if got := riskiest(a); got != "auto" {
		t.Errorf("riskiest = %q, want auto", got)
	}
	if got := startLevel(a, apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT); got != "auto" {
		t.Errorf("startLevel(AUTO_EDIT) = %q, want auto", got)
	}
}
