package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	secretUser = "ada"
	secretPass = "s3cret-Pa55-only-the-user-knows"
)

func newSecretFixture(t *testing.T) *fixture {
	dir := t.TempDir()
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = dir })
	return f
}

// askSecret has sidA's agent call request_secret with args, and returns
// the card it waits on.
func (f *fixture) askSecret(args any) *apppb.Request {
	f.t.Helper()
	b, _ := json.Marshal(args)
	f.send(sidA, "call request_secret "+string(b))
	return f.pending()
}

func (f *fixture) giveSecret(peer keywire.Peer, id string, values map[string]string) error {
	m := &apppb.AnswerSecret{RequestId: id}
	for name, v := range values {
		m.Values = append(m.Values, &apppb.SecretValue{Name: name, Value: v})
	}
	b, _ := proto.Marshal(m)
	h := f.app.commands()[answerSecretCommand]
	return asKeywire(f.app, peer, state.KindCommand, answerSecretCommand, func() error {
		return f.srv.Update(f.ctx, func(tx state.Tx) error {
			return h(f.ctx, state.Call{Payload: b, Tx: tx, Peer: peer})
		})
	})
}

// secretResult is what sidA's agent was told last.
func (f *fixture) secretResult() secretResult {
	f.t.Helper()
	f.waitIdle(sidA)
	var out secretResult
	said := strings.TrimPrefix(f.said(sidA), "agent:")
	if err := json.Unmarshal([]byte(said), &out); err != nil {
		f.t.Fatalf("request_secret said %q", said)
	}
	return out
}

// leaks fails if value is in any request or session row, the transcript,
// or err.
func (f *fixture) leaks(value string, errs ...error) {
	f.t.Helper()
	for _, coll := range []string{requests, sessions} {
		for key, b := range f.rows(coll) {
			if strings.Contains(string(b), value) {
				f.t.Fatalf("%s/%s holds the value", coll, key)
			}
		}
	}
	for _, it := range f.items(sidA) {
		if strings.Contains(it, value) {
			f.t.Fatalf("the transcript holds the value: %q", it)
		}
	}
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), value) {
			f.t.Fatalf("an error holds the value: %v", err)
		}
	}
	events, _ := f.feed(nil)
	for _, e := range events {
		if b, _ := proto.Marshal(e); strings.Contains(string(b), value) {
			f.t.Fatalf("an event holds the value: %v", e)
		}
	}
}

func TestSecretReachesOnlyItsFiles(t *testing.T) {
	f := newSecretFixture(t)
	r := f.askSecret(map[string]any{"label": "Sign in", "reason": "to deploy", "url": "https://example.com/tokens",
		"fields": []map[string]any{{"name": "user", "label": "User", "shown": true}, {"name": "pass", "label": "Password"}}})
	card := r.GetSecret()
	if card.GetLabel() != "Sign in" || len(card.GetFields()) != 2 || !card.GetFields()[0].GetShown() || card.GetFields()[1].GetShown() {
		t.Fatalf("card %v", card)
	}
	values := map[string]string{"user": secretUser, "pass": secretPass}

	// No one but the Network's own devices gives a secret, and a client
	// cannot mark one saved without giving it.
	for _, peer := range []keywire.Peer{peerOf(3, keywire.RoleGuest), peerOf(4, keywire.RoleOwner)} {
		if err := f.giveSecret(peer, r.GetId(), values); rejected(err) != "forbidden" {
			t.Fatalf("%v gave a secret: %v", peer.Role, err)
		}
	}
	f.reject("invalid", "request.answer", answer(r.GetId(), secretSaved, ""))
	var errs []error
	for _, bad := range []map[string]string{
		{"pass": secretPass},
		{"user": secretUser, "pass": secretPass + "\n" + secretPass},
		{"user": secretUser, "pass": secretPass, "other": secretPass},
		{"user": secretUser, "pass": strings.Repeat(secretPass, maxSecretLine/len(secretPass)+1)},
	} {
		err := f.giveSecret(peerOf(5, keywire.RoleMember), r.GetId(), bad)
		if rejected(err) != "invalid" {
			t.Fatalf("%d values: %v", len(bad), err)
		}
		errs = append(errs, err)
	}

	if err := f.giveSecret(peerOf(5, keywire.RoleMember), r.GetId(), values); err != nil {
		t.Fatal(err)
	}
	got := f.secretResult()
	if got.Status != "saved" || len(got.Files) != 2 {
		t.Fatalf("result %+v", got)
	}
	for name, path := range got.Files {
		b, err := os.ReadFile(path)
		if err != nil || string(b) != values[name] {
			t.Fatalf("%s holds %q, %v", name, b, err)
		}
		st, _ := os.Stat(path)
		if !privateMode(st.Mode()) {
			t.Fatalf("%s is %v", name, st.Mode())
		}
	}
	errs = append(errs, f.giveSecret(peerOf(5, keywire.RoleMember), r.GetId(), values))
	if rejected(errs[len(errs)-1]) != "not_found" {
		t.Fatalf("answered twice: %v", errs[len(errs)-1])
	}
	f.leaks(secretPass, errs...)
	if len(f.rows(requests)) != 0 {
		t.Fatal("request left behind")
	}
	events, _ := f.feed(nil)
	var opened *apppb.RequestOpened
	var closed *apppb.RequestClosed
	for _, e := range events {
		if o := e.GetRequestOpened(); o != nil && o.GetRequest() == r.GetId() {
			opened = o
		}
		if c := e.GetRequestClosed(); c != nil && c.GetRequest() == r.GetId() {
			closed = c
		}
	}
	if opened == nil || opened.GetKind() != apppb.RequestKind_REQUEST_KIND_SECRET || opened.GetTitle() != "Sign in" {
		t.Fatalf("request.opened = %v", opened)
	}
	if closed == nil || closed.GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED {
		t.Fatalf("request.closed = %v", closed)
	}
	if guestAllowedCommand(answerSecretCommand) {
		t.Fatal("guests must not be allowed request.answerSecret")
	}
}

func TestSecretMultilineKeepsItsLines(t *testing.T) {
	f := newSecretFixture(t)
	key := "-----BEGIN KEY-----\n" + secretPass + "\n-----END KEY-----\n"
	r := f.askSecret(map[string]any{"label": "Deploy key", "reason": "to push",
		"fields": []map[string]any{{"name": "key", "label": "Key", "multiline": true}}})
	if err := f.giveSecret(peerOf(5, keywire.RoleMember), r.GetId(), map[string]string{"key": key}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.secretResult().Files["key"]); string(b) != key {
		t.Fatalf("kept %q", b)
	}
}

func TestSecretDeclinedOrUnansweredWritesNothing(t *testing.T) {
	f := newSecretFixture(t)
	r := f.askSecret(map[string]any{"label": "Token", "reason": "for CI"})
	f.must("request.answer", answer(r.GetId(), secretDecline, ""))
	if got := f.secretResult(); got.Status != "declined" || got.File != "" {
		t.Fatalf("result %+v", got)
	}

	f.askSecret(map[string]any{"label": "Token", "reason": "for CI", "timeout_s": 1})
	if got := f.secretResult(); got.Status != "timed_out" {
		t.Fatalf("result %+v", got)
	}
	if len(f.rows(requests)) != 0 {
		t.Fatal("request left behind")
	}
	if files, _ := os.ReadDir(f.app.secretDir(sidA)); len(files) != 0 {
		t.Fatalf("kept %v", files)
	}
}

func TestSecretAsksArePlainCards(t *testing.T) {
	for _, args := range []map[string]any{
		{"reason": "no label"},
		{"label": "Token", "reason": "x", "url": "javascript:alert(1)"},
		{"label": "Token", "reason": "x", "fields": []map[string]any{{"name": "1st", "label": "First"}}},
		{"label": "Token", "reason": "x", "fields": []map[string]any{{"name": "a", "label": "A"}, {"name": "a", "label": "B"}}},
	} {
		if _, _, err := secretCard(decodeSecretArgs(t, args)); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}

func decodeSecretArgs(t *testing.T, args map[string]any) secretArgs {
	b, _ := json.Marshal(args)
	var in secretArgs
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestPastedSecretMovesToAFile(t *testing.T) {
	f := newSecretFixture(t)
	got := f.call(sidA, "request_secret", map[string]any{"value": secretPass})
	if got["status"] != "saved" || !strings.Contains(got["note"].(string), "already in the conversation") {
		t.Fatalf("result %v", got)
	}
	if b, _ := os.ReadFile(got["file"].(string)); string(b) != secretPass {
		t.Fatalf("kept %q", b)
	}
	for _, bad := range []string{`{"value":"x","label":"x"}`, `{"value":"x","timeout_s":10}`} {
		f.send(sidA, "call request_secret "+bad)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, "value goes alone") {
			t.Fatalf("%s: %s", bad, said)
		}
	}
	long := strings.Repeat("a", 80)
	req := &apppb.SecretRequest{Fields: []*apppb.SecretField{{Name: "a"}, {Name: "b"}}}
	_, _, err := secretValues(req, []*apppb.SecretValue{{Name: long, Value: "1"}, {Name: long, Value: "2"}})
	if rejected(err) != "invalid" || strings.Contains(err.Error(), long) {
		t.Fatalf("duplicate long name: %v", err)
	}
}

func TestSecretsGoWithTheirSessionOrInADay(t *testing.T) {
	f := newSecretFixture(t)
	a := f.app
	for _, s := range []string{sidA, sidB} {
		if _, err := a.writeSecrets(s, "r1", []string{"value"}, map[string]string{"value": secretPass}); err != nil {
			t.Fatal(err)
		}
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	if _, err := os.Stat(a.secretDir(sidA)); !os.IsNotExist(err) {
		t.Fatalf("archived session's secrets kept: %v", err)
	}

	old := a.secretPath(sidB, "r1", "value")
	fresh, err := a.writeSecrets(sidB, "r2", []string{"value"}, map[string]string{"value": secretPass})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expired := now.Add(-secretKeep - time.Minute)
	if err := os.Chtimes(old, expired, expired); err != nil {
		t.Fatal(err)
	}
	if err := a.sweepSecrets(f.ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("a day-old secret kept")
	}
	if _, err := os.Stat(fresh["value"]); err != nil {
		t.Fatal("a fresh secret swept")
	}
}

func TestSecretsKeptPerSessionAreBounded(t *testing.T) {
	f := newSecretFixture(t)
	for i := range maxSessionSecrets {
		if _, err := f.app.writeSecrets(sidA, newRequestID(), []string{"value"}, map[string]string{"value": secretPass}); err != nil {
			t.Fatalf("secret %d: %v", i, err)
		}
	}
	_, err := f.app.writeSecrets(sidA, newRequestID(), []string{"value"}, map[string]string{"value": secretPass})
	if rejected(err) != "full" {
		t.Fatalf("past the bound: %v", err)
	}
}

func TestGuestsNeverAnswerSecrets(t *testing.T) {
	g := &apppb.Grant{Session: sidA, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}
	r := &apppb.Request{SessionId: sidA, Kind: &apppb.Request_Secret{Secret: &apppb.SecretRequest{Label: "Token"}}}
	if canAnswer(g, r, keywire.Peer{Role: keywire.RoleGuest}) {
		t.Fatal("a guest may answer a secret")
	}
}
