package app

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// promptTime is a clock the prompt tests move by hand.
type promptTime struct {
	mu sync.Mutex
	at time.Time
}

func (c *promptTime) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *promptTime) pass(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

func newPromptFixture(t *testing.T, setup ...func(*App)) (*fixture, *promptTime) {
	clock := &promptTime{at: time.Now()}
	f, _ := newMessagingFixture(t, append(setup, func(a *App) { a.prompts.now = clock.now })...)
	return f, clock
}

// link has session's agent ask for a link in turn and call; it answers
// the prompt's id or the refusal.
func (f *fixture) link(session, turn, call string, q *apppb.OpenLinkPrompt) (string, error) {
	f.t.Helper()
	op, err := linkOp(session, turn, call, q.GetKey())
	if err != nil {
		return "", err
	}
	return f.app.openLink(withTurn(WithCall(f.ctx, call), turn), session, op, q)
}

func (f *fixture) prompt(id string) *apppb.Prompt {
	f.t.Helper()
	p := &apppb.Prompt{}
	b, ok := f.rows(promptRows)[id]
	if !ok {
		return nil
	}
	if err := proto.Unmarshal(b, p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) answerPrompt(peer keywire.Peer, id, action string) error {
	b, _ := proto.Marshal(&apppb.AnswerPrompt{Prompt: id, Action: action})
	return asKeywire(f.app, peer, state.KindCommand, promptAnswerCommand, func() error {
		return f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.answerPrompt(f.ctx, state.Call{Payload: b, Tx: tx, Peer: peer})
		})
	})
}

func rejectedAs(t *testing.T, code string, err error) {
	t.Helper()
	var r *state.Rejection
	if !errors.As(err, &r) || r.Code != code {
		t.Fatalf("got %v, want rejection %s", err, code)
	}
}

var signIn = &apppb.OpenLinkPrompt{Title: "Sign in to the CI", Url: "https://ci.example.com/login?x=1", Reason: "to read the logs"}

// A request_link whose answer was lost and is sent again finds the prompt
// it opened, while open and once closed and its row gone; the same call
// id in another turn is another request.
func TestALinkSentAgainFindsItsPrompt(t *testing.T) {
	f, clock := newPromptFixture(t)
	id, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil || again != id || len(f.rows(promptRows)) != 1 {
		t.Fatalf("sent again: %s %v, %d rows", again, err, len(f.rows(promptRows)))
	}
	if s := f.session(sidA); s.GetPromptCount() != 1 {
		t.Fatalf("prompt_count %d", s.GetPromptCount())
	}
	other := proto.Clone(signIn).(*apppb.OpenLinkPrompt)
	other.Title = "Something else"
	_, err = f.link(sidA, "t1", "c1", other)
	rejectedAs(t, "op_conflict", err)
	// The same call id in the next turn is a new link, refused while the
	// first is offered.
	_, err = f.link(sidA, "t2", "c1", signIn)
	rejectedAs(t, "link_pending", err)

	if err := f.answerPrompt(peerOf(1, keywire.RoleMember), id, "dismiss"); err != nil {
		t.Fatal(err)
	}
	clock.pass(closedPromptAge + time.Minute)
	if _, err := f.app.sweepPrompts(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.prompt(id) != nil {
		t.Fatal("a closed prompt's row outlived its hour")
	}
	again, err = f.link(sidA, "t1", "c1", signIn)
	if err != nil || again != id || len(f.rows(promptRows)) != 0 {
		t.Fatalf("sent again once closed: %s %v", again, err)
	}
	if _, err := linkOp(sidA, "t3", "", ""); err == nil || !strings.Contains(err.Error(), "key required") {
		t.Fatalf("no call id and no key: %v", err)
	}
	// A day on, the key is past its age whether or not the sweep has
	// removed it.
	clock.pass(promptKeyAge)
	if again, err = f.link(sidA, "t1", "c1", signIn); err != nil || again == id {
		t.Fatalf("a day later: %s %v, want a new prompt", again, err)
	}
}

// A session that used its keys for the day opens no more links, and
// another session still does.
func TestASessionsLinkKeysRunOutAlone(t *testing.T) {
	f, clock := newPromptFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var sp sessionPrompts
		at := clock.now().Add(-time.Hour).UnixMilli()
		for range promptKeysPerSession {
			sp.Keys = append(sp.Keys, sessionKey{Prompt: "gone", Created: at})
		}
		return saveLedgerRow(tx, promptSessionRows, sidA, &sp)
	}); err != nil {
		t.Fatal(err)
	}
	_, err := f.link(sidA, "t1", "c1", signIn)
	rejectedAs(t, "ledger_full", err)
	if _, err := f.link(sidB, "t1", "c1", signIn); err != nil {
		t.Fatalf("another session: %v", err)
	}
}

// Of two devices answering, the first wins and the other is told; an
// answer after the expiry loses to it; neither a guest nor a device paired
// for a while answers, and the audit names the host, never the URL.
func TestTheFirstAnswerBeforeTheExpiryWins(t *testing.T) {
	devices := newFakeDevices()
	f, clock := newPromptFixture(t, func(a *App) { a.Devices = devices })
	phone, laptop, borrowed := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember), peerOf(3, keywire.RoleMember)
	devices.stand(phone.Key.String(), "member")
	devices.stand(laptop.Key.String(), "member")
	devices.stand(borrowed.Key.String(), "temporary")
	guest := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key{6}, Guest: &keywire.GuestPeer{}}

	id, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil {
		t.Fatal(err)
	}
	rejectedAs(t, "forbidden", f.answerPrompt(guest, id, "open"))
	rejectedAs(t, "forbidden", f.answerPrompt(borrowed, id, "open"))
	tok := &apppb.Token{Id: "0011223344556677", Scope: networkScope(), Level: apppb.TokenLevel_TOKEN_LEVEL_MANAGE}
	if err := f.app.Authorize(withToken(f.ctx, tok), state.AuthRequest{Peer: keywire.Peer{Key: tokenPeerKey(tok.GetId())}, Kind: state.KindCommand, Name: promptAnswerCommand}); err == nil {
		t.Fatal("a token answered a prompt")
	}
	if err := f.answerPrompt(phone, id, "open"); err != nil {
		t.Fatal(err)
	}
	rejectedAs(t, "closed", f.answerPrompt(laptop, id, "dismiss"))
	if c := f.prompt(id).GetClosed(); c.GetAction() != "open" || string(c.GetBy()) != string(phone.Key[:]) {
		t.Fatalf("closed %v", c)
	}
	for _, b := range f.rows("audit") {
		if strings.Contains(string(b), "login") {
			t.Fatal("the audit holds the link's URL")
		}
	}

	clock.pass(linkGap)
	late, err := f.link(sidA, "t2", "c1", &apppb.OpenLinkPrompt{Title: "Again", Url: "https://example.com", TimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	clock.pass(time.Minute)
	rejectedAs(t, "expired", f.answerPrompt(phone, late, "open"))
	// Expired, if not yet swept, it is read as closed, and a new link
	// closes it before it opens.
	status, err := f.app.statusTool(f.ctx, sidA, json.RawMessage(`{"prompt":"`+late+`"}`))
	if err != nil || !strings.Contains(status, `"expired"`) {
		t.Fatalf("request_status: %s %v", status, err)
	}
	args, _ := proto.Marshal(&apppb.ListPrompts{})
	b, err := promptLister{f.app}.Query(f.ctx, keywire.Peer{}, args)
	listed := &apppb.ListedPrompts{}
	if err != nil || proto.Unmarshal(b, listed) != nil || listed.GetPrompts()[len(listed.GetPrompts())-1].GetPrompt().GetClosed().GetOutcome() != apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED {
		t.Fatalf("prompt.list: %v %v", listed, err)
	}
	if _, err := f.link(sidA, "t3", "c1", signIn); err != nil {
		t.Fatalf("a link after one expired: %v", err)
	}
	if c := f.prompt(late).GetClosed(); c.GetOutcome() != apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED {
		t.Fatalf("closed %v", c)
	}
	if n := f.session(sidA).GetPromptCount(); n != 1 {
		t.Fatalf("prompt_count %d", n)
	}
}

// A message sent while a link is offered, as by a client that knows
// nothing of prompts, withdraws it; a Node started again still expires a
// prompt by the time it was given.
func TestALinkEndsWithTheNextMessageOrItsTimeAcrossARestart(t *testing.T) {
	f, clock := newPromptFixture(t)
	id, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil {
		t.Fatal(err)
	}
	f.send(sidA, "done, thanks")
	f.waitIdle(sidA)
	c := f.prompt(id).GetClosed()
	if c.GetOutcome() != apppb.PromptOutcome_PROMPT_OUTCOME_WITHDRAWN || c.GetReason() != apppb.PromptWithdrawal_PROMPT_WITHDRAWAL_SUPERSEDED || f.session(sidA).GetPromptCount() != 0 {
		t.Fatalf("closed %v, prompt_count %d", c, f.session(sidA).GetPromptCount())
	}

	soon := &apppb.OpenLinkPrompt{Title: "Soon", Url: "http://localhost:8080/x", TimeoutS: 1}
	id, err = f.link(sidB, "t1", "c1", soon)
	if err != nil {
		t.Fatal(err)
	}
	f.stop()
	clock.pass(promptKeyAge + time.Minute)
	f.app = New(f.offered)
	f.app.prompts.now = clock.now
	f.srv = openState(f.app, f.store)
	f.start()
	f.eventually("the prompt expired", func() bool {
		return f.prompt(id).GetClosed().GetOutcome() == apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED
	})
	// Its row is kept another hour, but its key is a day old: the request
	// sent again is a new one.
	if again, err := f.link(sidB, "t1", "c1", soon); err != nil || again == id {
		t.Fatalf("sent again a day later: %s %v", again, err)
	}
}

// A Node started again after a day offline, asked for a link before its
// first sweep, closes the link it left open before opening the new one.
func TestALinkAfterADayOfflineClosesTheOneLeftOpen(t *testing.T) {
	f, clock := newPromptFixture(t)
	old, err := f.link(sidA, "t1", "c1", &apppb.OpenLinkPrompt{Title: "Old", Url: "https://example.com", TimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	f.stop()
	clock.pass(promptKeyAge + time.Hour)
	f.app = New(f.offered)
	f.app.prompts.now = clock.now
	f.srv = openState(f.app, f.store)
	if _, err := f.link(sidA, "t2", "c1", signIn); err != nil {
		t.Fatal(err)
	}
	if c := f.prompt(old).GetClosed(); c.GetOutcome() != apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED {
		t.Fatalf("the old link: closed %v", c)
	}
	if n := f.session(sidA).GetPromptCount(); n != 1 {
		t.Fatalf("prompt_count %d", n)
	}
}

func TestALinkShowsItsHostInASCII(t *testing.T) {
	for in, want := range map[string]string{
		"https://Example.COM/a":      "example.com",
		"http://[::1]:8080/":         "[::1]:8080",
		"https://example.com:0443/":  "example.com",
		"https://example.com:08443/": "example.com:8443",
		"http://[::1]/":              "[::1]",
		"http://127.0.0.1/":          "127.0.0.1",
	} {
		if got, err := linkHost(in); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	// Hosts a browser writes otherwise than the Node would show them.
	for _, in := range []string{"http://[::FFFF:127.0.0.1]/", "http://[0:0::1]/", "http://0x7f.1/", "http://127.1/", "http://example.123/", "https://example.com:0/"} {
		if got, err := linkHost(in); err == nil {
			t.Errorf("%s shown as %q", in, got)
		}
	}
	// Cyrillic letters that read as "apple".
	if got, err := linkHost("https://\u0430\u0440\u0440\u04cf\u0435.com/login"); err != nil || !strings.HasPrefix(got, "xn--") || !strings.HasSuffix(got, ".com") {
		t.Errorf("look-alike host shown as %q %v", got, err)
	}
}
