package app

import (
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// newAskingFixture is a messaging fixture whose Node asks the user before
// it starts what an agent asks for, as a Node does by default.
func newAskingFixture(t *testing.T) *fixture {
	f, _ := newMessagingFixture(t)
	f.must("node.setStart", &apppb.StartSettings{})
	return f
}

// startAsked has session A ask to start one and returns what the user is
// asked.
func (f *fixture) startAsked(args string) *apppb.Request {
	f.t.Helper()
	f.send(sidA, "call session_create "+args)
	r := f.pending()
	if r.GetStart() == nil || r.GetSessionId() != sidA {
		f.t.Fatalf("asked %v", r)
	}
	return r
}

// startedBesides is the session made besides A and B.
func (f *fixture) startedBesides() *apppb.Session {
	f.t.Helper()
	for id := range f.rows(sessions) {
		if id != sidA && id != sidB {
			return f.session(id)
		}
	}
	return nil
}

func TestAStartWaitsForTheUserAndTakesWhatTheyChange(t *testing.T) {
	f := newAskingFixture(t)
	r := f.startAsked(`{"prompt":"go","title":"Review","wait_seconds":4}`)
	plan := r.GetStart().GetChoice()
	_, self := f.app.self()
	if plan.GetNode() != self.String() || plan.GetAgent() != "gate" || plan.GetPermission() != "ask" ||
		plan.GetCwd() != f.session(sidA).GetCwd() || plan.GetTitle() != "Review" || !plan.GetChild() || r.GetStart().GetPrompt() != "go" {
		t.Fatalf("plan %v", plan)
	}
	if f.startedBesides() != nil {
		t.Fatal("started before the user said")
	}
	// The user may pick a level riskier than the starter's.
	choice := proto.CloneOf(plan)
	choice.Title, choice.Permission, choice.Child, choice.Prompt = "Mine", "full", false, "go, as I changed it"
	f.must("request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: startOption, Start: choice})
	f.waitIdle(sidA)
	s := f.startedBesides()
	if s == nil || s.GetTitle() != "Mine" || s.GetPermission() != "full" || s.GetParent() != "" {
		t.Fatalf("started %v; A said %q", s, f.said(sidA))
	}
	f.waitIdle(s.GetId())
	if items := f.items(s.GetId()); len(items) == 0 || !strings.Contains(items[0], "go, as I changed it") {
		t.Fatalf("it was sent %v", items)
	}
}

func TestACancelledStartStartsNothing(t *testing.T) {
	f := newAskingFixture(t)
	r := f.startAsked(`{"prompt":"go","wait_seconds":4}`)
	f.must("request.answer", answer(r.GetId(), cancelOption, ""))
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (declined)") || f.startedBesides() != nil {
		t.Fatalf("A said %q", said)
	}
}

func TestARememberedStartIsNotAskedAgain(t *testing.T) {
	f := newAskingFixture(t)
	r := f.startAsked(`{"prompt":"go","wait_seconds":4}`)
	choice := proto.CloneOf(r.GetStart().GetChoice())
	choice.Permission = "full"
	f.must("request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: startOption, Start: choice, Remember: true})
	f.waitIdle(sidA)
	first := f.startedBesides()
	f.must("session.archive", &apppb.ArchiveSession{SessionId: first.GetId()})

	got := f.call(sidA, "session_create", map[string]any{"prompt": "again", "child": false, "wait_seconds": 4})
	if got["session"] == nil {
		t.Fatalf("second start: %v", got)
	}
	for id := range f.rows(sessions) {
		if s := f.session(id); id != sidA && id != sidB && id != first.GetId() && s.GetPermission() != "full" {
			t.Fatalf("the kept level was not used: %v", s)
		}
	}
}

func TestAStartIsAnsweredOnlyWithAValidChoice(t *testing.T) {
	f := newAskingFixture(t)
	r := f.startAsked(`{"prompt":"go","wait_seconds":4}`)
	plan := r.GetStart().GetChoice()
	bad := proto.CloneOf(plan)
	bad.Cwd = "relative/dir"
	f.reject("invalid", "request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: startOption, Start: bad})
	f.reject("invalid", "request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: startOption})
	f.reject("invalid", "request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: cancelOption, Remember: true})
	kept := proto.CloneOf(plan)
	kept.Permission = dangerous
	f.reject("invalid", "request.answer", &apppb.AnswerRequest{RequestId: r.GetId(), OptionId: startOption, Start: kept, Remember: true})
	f.must("request.answer", answer(r.GetId(), cancelOption, ""))
	f.waitIdle(sidA)

	// Settings keep one choice per agent.
	f.reject("invalid", "node.setStart", &apppb.StartSettings{Choices: []*apppb.StartChoice{{Agent: "gate"}, {Agent: "gate"}}})
}

func TestAStartIsNotAGuestsToAnswer(t *testing.T) {
	g := &apppb.Grant{Session: sidA, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}
	r := &apppb.Request{SessionId: sidA, Kind: &apppb.Request_Start{Start: &apppb.StartRequest{Choice: &apppb.StartChoice{Agent: "gate"}}}}
	if canAnswer(g, r, keywire.Peer{}) {
		t.Fatal("a guest may answer a start")
	}
}

// A start confirmation nobody answers ends the call, withdrawn, instead of
// holding the calling turn indefinitely.
func TestAStartNobodyAnswersEndsTheCall(t *testing.T) {
	was := consentTimeout
	consentTimeout = 100 * time.Millisecond
	t.Cleanup(func() { consentTimeout = was })
	f := newAskingFixture(t)
	start := time.Now()
	f.send(sidA, `call session_create {"prompt":"go","wait_seconds":4}`)
	f.waitIdle(sidA)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
	if said := f.said(sidA); !strings.Contains(said, "refused (consent_timeout)") {
		t.Fatalf("A said %q", said)
	}
	if n := len(f.rows(requests)); n != 0 || f.startedBesides() != nil {
		t.Fatalf("%d requests left, started %v", n, f.startedBesides())
	}
}
