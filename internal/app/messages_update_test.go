package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// refusedTo checks that session id's call was refused with code, and
// changed nothing of target.
func (f *fixture) refusedTo(id, call, code, target string) {
	f.t.Helper()
	was := f.session(target)
	f.send(id, call)
	f.waitIdle(id)
	if said := f.said(id); !strings.Contains(said, "refused ("+code+")") {
		f.t.Fatalf("%s said %q", id[:1], said)
	}
	if s := f.session(target); s.GetTitle() != was.GetTitle() || s.GetPermission() != was.GetPermission() {
		f.t.Fatalf("%s changed: %v", target[:1], s)
	}
}

func TestASessionChangesItselfButNeverToRiskier(t *testing.T) {
	f, _ := newMessagingFixture(t)
	got := f.call(sidA, "session_update", map[string]any{"title": "Renamed", "model": ""})
	if got["title"] != "Renamed" || got["permission"] != "ask" || f.session(sidA).GetTitle() != "Renamed" {
		t.Fatalf("update: %v", got)
	}
	f.refusedTo(sidA, `call session_update {"permission":"full"}`, "forbidden", sidA)
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Permission: proto.String("full"), PermissionRevision: proto.Int64(f.session(sidA).GetPermissionRevision())})
	if got := f.call(sidA, "session_update", map[string]any{"permission": "ask"}); got["permission"] != "ask" {
		t.Fatalf("lowered: %v", got)
	}
}

// consent sends call to session id, waits for the Node to ask its user,
// answers option, and returns the request and what id then said.
func (f *fixture) consent(id, call, option string) (*apppb.Request, string) {
	f.t.Helper()
	f.send(id, call)
	var r *apppb.Request
	for r == nil {
		if f.ctx.Err() != nil {
			f.t.Fatalf("%s asked nothing; said %q", id[:1], f.said(id))
		}
		for _, b := range f.rows(requests) {
			got := &apppb.Request{}
			if proto.Unmarshal(b, got) == nil && got.GetSessionId() == id {
				r = got
			}
		}
	}
	if !r.GetPermission().GetNode() {
		f.t.Fatalf("request %v", r)
	}
	f.must("request.answer", answer(r.GetId(), option, "not that one"))
	f.waitIdle(id)
	return r, f.said(id)
}

func TestASessionChangesWhatItDidNotStartOnlyAsTheUserLets(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.call(sidA, "session_create", map[string]any{"prompt": "go", "wait_seconds": 4})["session"].(string)
	p, _ := uri.Parse(child)
	cid := p.Session.String()
	own := f.call(sidA, "session_create", map[string]any{"prompt": "go", "child": false, "wait_seconds": 4})["session"].(string)

	got := f.call(sidA, "session_update", map[string]any{"session": child, "title": "Reviewer"})
	if got["title"] != "Reviewer" {
		t.Fatalf("update: %v", got)
	}
	// Not above its starter's level, whatever the child's own.
	f.refusedTo(sidA, fmt.Sprintf(`call session_update {"session":%q,"permission":"full"}`, child), "forbidden", cid)
	// Another's session, another's child, one started as a session of its
	// own, or its own starter: only if the user lets it.
	for _, tc := range []struct{ from, target string }{
		{sidA, f.app.sessionURI(sidB)},
		{sidB, child},
		{sidA, own},
		{cid, f.app.sessionURI(sidA)},
	} {
		t2, _ := uri.Parse(tc.target)
		_, said := f.consent(tc.from, fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, tc.target), consentDeny)
		if !strings.Contains(said, "refused (declined): the user did not allow it: not that one") || f.session(t2.Session.String()).GetTitle() == "Mine" {
			t.Fatalf("%s said %q", tc.from[:1], said)
		}
	}
	r, said := f.consent(sidA, fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, f.app.sessionURI(sidB)), consentAllow)
	if title := r.GetPermission().GetTitle(); !strings.HasPrefix(title, `"title a" (`) || !strings.Contains(title, `) wants to change "title b" (`) || !strings.HasSuffix(title, `: title to "Mine"`) {
		t.Fatalf("asked %q", r.GetPermission().GetTitle())
	}
	if !strings.Contains(said, `"title":"Mine"`) || f.session(sidB).GetTitle() != "Mine" {
		t.Fatalf("A said %q", said)
	}
	// Allowed, still no riskier than its own level.
	_, said = f.consent(sidA, fmt.Sprintf(`call session_update {"session":%q,"permission":"full"}`, f.app.sessionURI(sidB)), consentAllow)
	if !strings.Contains(said, "refused (forbidden)") || f.session(sidB).GetPermission() != "ask" {
		t.Fatalf("A said %q", said)
	}
	remote := strings.Replace(child, "/nodes/", "/nodes/c", 1)[:len(child)-len(cid)-len("/sessions/")] + "/sessions/" + cid
	f.refusedTo(sidA, fmt.Sprintf(`call session_update {"session":%q,"title":"Mine"}`, remote), "unsupported", cid)
}

// A consent nobody answers ends the call, withdrawn, instead of holding
// the calling turn until it is cancelled.
func TestAConsentNobodyAnswersEndsTheCall(t *testing.T) {
	was := consentTimeout
	consentTimeout = 100 * time.Millisecond
	t.Cleanup(func() { consentTimeout = was })
	f, _ := newMessagingFixture(t)
	start := time.Now()
	f.send(sidA, fmt.Sprintf(`call session_update {"session":%q,"parent":%q}`, f.app.sessionURI(sidB), f.app.sessionURI(sidA)))
	f.waitIdle(sidA)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
	if said := f.said(sidA); !strings.Contains(said, "refused (consent_timeout)") {
		t.Fatalf("A said %q", said)
	}
	if n := len(f.rows(requests)); n != 0 || f.session(sidB).GetParent() != "" {
		t.Fatalf("%d requests left, B's parent %q", n, f.session(sidB).GetParent())
	}
}

// Moving a session at work under another at work answers at once: a
// turn under way holds neither.
func TestReparentingSessionsAtWorkDoesNotWait(t *testing.T) {
	f, c := newMessagingFixture(t)
	moved, parent := f.startedChild("hold", 0), f.startedChild("hold", 0)
	for _, id := range []string{moved, parent} {
		for f.session(id).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
			if f.ctx.Err() != nil {
				t.Fatal("never started")
			}
			time.Sleep(time.Millisecond)
		}
	}
	start := time.Now()
	got := f.call(sidA, "session_update", map[string]any{"session": f.app.sessionURI(moved), "parent": f.app.sessionURI(parent)})
	if took := time.Since(start); took > 10*time.Second || got["parent"] != f.app.sessionURI(parent) {
		t.Fatalf("after %s: %v", took, got)
	}
	close(c.hold)
	f.waitIdle(moved)
	f.waitIdle(parent)
}

func TestTheNodesOwnRequestsAreNotAGuestsToAnswer(t *testing.T) {
	g := &apppb.Grant{Session: sidA, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}
	r := &apppb.Request{SessionId: sidA, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "turn_cancel", Node: true}}}
	if canAnswer(g, r, keywire.Peer{}) {
		t.Fatal("a guest may answer the Node's request")
	}
}
