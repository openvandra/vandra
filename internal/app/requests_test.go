package app

import (
	"errors"
	keywire "github.com/Bowl42/keywire/go"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// pending waits for session sid's turn to ask, and returns the request.
func (f *fixture) pending() *apppb.Request {
	f.t.Helper()
	for f.ctx.Err() == nil {
		for _, b := range f.rows(requests) {
			r := &apppb.Request{}
			if err := proto.Unmarshal(b, r); err != nil {
				f.t.Fatal(err)
			}
			return r
		}
		time.Sleep(time.Millisecond)
	}
	f.t.Fatal("no request")
	return nil
}

func answer(id, option, msg string) *apppb.AnswerRequest {
	return &apppb.AnswerRequest{RequestId: id, OptionId: option, Message: msg}
}

func TestPermissionAnsweredByUser(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	if r.GetSessionId() != sid || r.GetPermission().GetTitle() != "ls" || r.GetCreatedMs() == 0 {
		t.Fatalf("request %v", r)
	}
	f.reject("invalid", "request.answer", answer(r.GetId(), "maybe", ""))
	f.reject("invalid", "request.answer", answer(r.GetId(), "deny", string(make([]byte, maxMessage+1))))
	f.must("request.answer", answer(r.GetId(), "deny", "not now"))
	if err := f.do("request.answer", answer(r.GetId(), "allow", "")); err == nil {
		t.Fatal("second answer accepted")
	}
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask", "agent:answer:deny:not now")
	if len(f.rows(requests)) != 0 {
		t.Fatal("request left behind")
	}
}

func TestRequestShowsWhatCameBeforeIt(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("ask first"))
	f.started("ask first")
	r := f.pending()
	// The prompt the agent wrote is published with the request it then
	// made, not only once the agent shows something live.
	if _, head := f.app.transcripts.head(sid); head != 1 {
		t.Fatalf("transcript published up to %d with the request, want 1", head)
	}
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask first", "agent:answer:allow")
}

func TestAnswerThatFailsToCommitIsNotDelivered(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	payload, _ := proto.Marshal(answer(r.GetId(), "allow", ""))
	errAbort := errors.New("abort")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := f.app.commands()["request.answer"](f.ctx, state.Call{Payload: payload, Tx: tx, Peer: keywire.Peer{Role: keywire.RoleMember}}); err != nil {
			return err
		}
		return errAbort
	}); !errors.Is(err, errAbort) {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_RUNNING || f.pending().GetAnswer() != nil {
		t.Fatal("rolled-back answer reached the agent")
	}
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask", "agent:answer:allow:")
}

func TestCancellingTurnWithdrawsRequest(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("last turn %s", got)
	}
	if len(f.rows(requests)) != 0 {
		t.Fatal("request left behind")
	}
	f.reject("not_found", "request.answer", answer(r.GetId(), "allow", ""))
}

func reply(id string, choices ...string) *apppb.QuestionAnswer {
	return &apppb.QuestionAnswer{QuestionId: id, Choices: choices}
}

func answers(id, msg string, a ...*apppb.QuestionAnswer) *apppb.AnswerRequest {
	return &apppb.AnswerRequest{RequestId: id, Message: msg, Answers: a}
}

func TestQuestionsAnsweredByUser(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("question"))
	f.started("question")
	r := f.pending()
	id := r.GetId()
	typed := &apppb.QuestionAnswer{QuestionId: "db", Text: "MySQL"}
	for name, bad := range map[string]*apppb.AnswerRequest{
		"an option":            answer(id, "allow", ""),
		"one question only":    answers(id, "", reply("db", "SQLite")),
		"unknown question":     answers(id, "", reply("db", "SQLite"), reply("cache", "Docs")),
		"question twice":       answers(id, "", reply("db", "SQLite"), reply("db", "Postgres")),
		"unknown choice":       answers(id, "", reply("db", "Mongo"), reply("extras", "Docs")),
		"two picks for one":    answers(id, "", reply("db", "SQLite", "Postgres"), reply("extras", "Docs")),
		"same pick twice":      answers(id, "", reply("db", "SQLite"), reply("extras", "Docs", "Docs")),
		"empty answer":         answers(id, "", reply("db"), reply("extras", "Docs")),
		"typed where not let":  answers(id, "", typed, &apppb.QuestionAnswer{QuestionId: "extras", Text: "all"}),
		"picked and typed":     answers(id, "", &apppb.QuestionAnswer{QuestionId: "db", Choices: []string{"SQLite"}, Text: "x"}, reply("extras", "Docs")),
		"typed too long":       answers(id, "", &apppb.QuestionAnswer{QuestionId: "db", Text: string(make([]byte, maxAnswerText+1))}, reply("extras", "Docs")),
		"message with answers": answers(id, "why", typed, reply("extras", "Docs")),
	} {
		if err := f.do("request.answer", bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	f.must("request.answer", answers(id, "", typed, reply("extras", "Docs", "Tests")))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:question", "agent:answers:db=MySQL,extras=Docs+Tests:")
}

func TestQuestionsDeclinedByUser(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("question"))
	f.started("question")
	f.must("request.answer", answers(f.pending().GetId(), "just pick one"))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:question", "agent:answers::just pick one")
}
