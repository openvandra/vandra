package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func localCode(err error) string {
	var ce *localCallError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// Of devices answering at once, only the one whose answer won is given
// the link; sent again under its op, its answer is the same, and under
// another op it is told the prompt closed.
func TestOnlyTheAnswerThatWonIsGivenTheLink(t *testing.T) {
	devices := newFakeDevices()
	f, _ := newPromptFixture(t, func(a *App) { a.Devices = devices })
	id, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil {
		t.Fatal(err)
	}
	keys := []keywire.Key{{1}, {2}, {3}, {4}}
	for _, k := range keys {
		devices.stand(k.String(), "member")
	}
	answer := func(k keywire.Key, op string) ([]byte, error) {
		return f.app.CallAsDevice(WithOp(f.ctx, op), k, promptAnswerCommand, []byte(`{"prompt":"`+id+`","action":"open"}`))
	}
	type got struct {
		out []byte
		err error
	}
	results := make([]got, len(keys))
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := answer(k, "op-"+strconv.Itoa(i))
			results[i] = got{out, err}
		}()
	}
	wg.Wait()
	won := -1
	for i, r := range results {
		switch {
		case r.err == nil && won < 0 && bytes.Contains(r.out, []byte(signIn.Url)):
			won = i
		case localCode(r.err) != "closed" || bytes.Contains(r.out, []byte(signIn.Url)):
			t.Fatalf("device %d answered %s %v", i, r.out, r.err)
		}
	}
	if won < 0 {
		t.Fatal("no answer won")
	}
	again, err := answer(keys[won], "op-"+strconv.Itoa(won))
	if err != nil || !bytes.Equal(again, results[won].out) {
		t.Fatalf("sent again under its op: %s %v", again, err)
	}
	if out, err := answer(keys[won], "another"); localCode(err) != "closed" || len(out) != 0 {
		t.Fatalf("under another op: %s %v", out, err)
	}
}

// A token lists prompts, its own Node's and another's, without what they
// say or link to; a device paired for a while neither lists nor follows
// them.
func TestATokenListsPromptsWithoutTheirLinks(t *testing.T) {
	devices := newFakeDevices()
	devices.stand(keywire.Peer{}.Key.String(), "member")
	borrowed := keywire.Key{9}
	devices.stand(borrowed.String(), "temporary")
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Devices = devices })
	for i, f := range []*fixture{one, two} {
		p := &apppb.Prompt{Id: "prompt" + strconv.Itoa(i), SessionId: sidA, CreatedMs: 1, ExpiresMs: time.Now().Add(time.Hour).UnixMilli(),
			Kind: &apppb.Prompt_Link{Link: &apppb.LinkPrompt{Title: signIn.Title, Reason: signIn.Reason, Url: signIn.Url, Host: "ci.example.com"}}}
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return putPrompt(tx, p) }); err != nil {
			t.Fatal(err)
		}
	}
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	code, got := one.api(loopback, token, promptListQuery, "{}")
	raw, _ := json.Marshal(got)
	if code != http.StatusOK || len(got["prompts"].([]any)) != 2 {
		t.Fatalf("prompt.list: %d %s", code, raw)
	}
	for _, secret := range []string{"ci.example.com", signIn.Title, signIn.Reason} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("a token was shown %q: %s", secret, raw)
		}
	}
	peer := keywire.Peer{Key: borrowed, Role: keywire.RoleMember}
	for kind, name := range map[state.Kind]string{state.KindQuery: promptListQuery, state.KindSubscribe: promptRows, state.KindCommand: promptAnswerCommand} {
		if err := one.app.Authorize(one.ctx, state.AuthRequest{Peer: peer, Kind: kind, Name: name}); err == nil {
			t.Errorf("a device paired for a while was let %s", name)
		}
	}
}

// Only the person's own message withdraws a link, not one a token sends
// (a guest's: TestAGuestsMessageLeavesALinkOffered).
func TestALinkStaysForATokensMessage(t *testing.T) {
	f, _ := newPromptFixture(t)
	id, err := f.link(sidA, "t1", "c1", signIn)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.sendAs(tx, &apppb.SendMessage{SessionId: sidA, Text: "from a token"}, nil, "token", &apppb.TokenSender{Id: "t"})
	}); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(sidA)
	if c := f.prompt(id).GetClosed(); c != nil {
		t.Fatalf("closed by a token's message: %v", c)
	}
}

// A token reading a session, whole or as it goes, is shown a call that
// offered a link, not the link.
func TestATokenIsNotShownALinkTheAgentOffered(t *testing.T) {
	f, c := newMessagingFixture(t)
	const secret = "code=s3cret"
	args := `{"url":"https://ci.example.com/login?` + secret + `"}`
	if err := c.write(SessionRef{ID: sidA}, "link", "l1", args); err != nil {
		t.Fatal(err)
	}
	f.app.liveLogs.put(sidA, &turn{}, &apppb.Item{Id: "l2", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
		CallId: "l2", Tool: "execute", Title: "MCP Tool request_link", Input: args}}}, "")
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, name := range []string{readSessionQuery, followSessionQuery} {
		code, got := f.api(loopback, token, name, `{"session":"`+sidA+`"}`)
		raw, _ := json.Marshal(got)
		if code != http.StatusOK || !strings.Contains(string(raw), "request_link") || strings.Contains(string(raw), secret) {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
	}
}
