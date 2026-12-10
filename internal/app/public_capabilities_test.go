package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func connectMemberClient(t *testing.T, f *fixture) *state.Client {
	t.Helper()
	p := newNodePair(t)
	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "phone", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !dev.Connected(p.k1.Public) {
		if time.Now().After(deadline) {
			t.Fatal("member device did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	return cl
}

func TestAgentToolCatalogueMatchesPublicContract(t *testing.T) {
	a := New()
	want := []string{
		"browser_act",
		"browser_console",
		"browser_evaluate",
		"browser_list",
		"browser_media",
		"browser_open",
		"browser_outline",
		"browser_screenshot",
		"file_show",
		"message_send",
		"message_wait",
		"request_secret",
		"session_archive",
		"session_create",
		"session_follow",
		"session_list",
		"session_read",
		"session_update",
		"turn_cancel",
	}
	var got []string
	for _, tool := range a.tools {
		got = append(got, tool.Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("offered tools = %v, want %v", got, want)
	}
}

func TestRequestSecretPublicCommandAndReplay(t *testing.T) {
	f := newSecretFixture(t)
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Unknown session is rejected as not_found; invalid card as invalid.
	missing, _ := proto.Marshal(&apppb.OpenSecretRequest{SessionId: "missing", Label: "Token", Reason: "for CI"})
	var rej *state.Rejection
	if _, err := cl.CommandResult(ctx, [16]byte{50}, requestSecretCommand, missing); !errors.As(err, &rej) || rej.Code != "not_found" {
		t.Fatalf("missing session err = %v, want not_found", err)
	}
	bad, _ := proto.Marshal(&apppb.OpenSecretRequest{SessionId: sidA, Reason: "no label"})
	if _, err := cl.CommandResult(ctx, [16]byte{51}, requestSecretCommand, bad); !errors.As(err, &rej) || rej.Code != "invalid" {
		t.Fatalf("invalid card err = %v, want invalid", err)
	}

	// Open a secret request and replay with the same command key.
	payload, _ := proto.Marshal(&apppb.OpenSecretRequest{
		SessionId: sidA,
		Label:     "Deploy token",
		Reason:    "to push",
		Fields:    []*apppb.SecretField{{Name: "token", Label: "Token"}},
	})
	cmdID := [16]byte{52}
	first, err := cl.CommandResult(ctx, cmdID, requestSecretCommand, payload)
	if err != nil {
		t.Fatalf("request.secret: %v", err)
	}
	second, err := cl.CommandResult(ctx, cmdID, requestSecretCommand, payload)
	if err != nil {
		t.Fatalf("request.secret replay: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("request.secret replay mismatch")
	}
	var opened apppb.SecretRequestOpened
	if err := proto.Unmarshal(first, &opened); err != nil || opened.GetRequestId() == "" {
		t.Fatalf("opened = %+v, %v", &opened, err)
	}
	if got := len(f.rows(requests)); got != 1 {
		t.Fatalf("pending requests = %d, want 1", got)
	}

	// Answer it via request.answerSecret and verify the file holds the value.
	ans, _ := proto.Marshal(&apppb.AnswerSecret{
		RequestId: opened.GetRequestId(),
		Values:    []*apppb.SecretValue{{Name: "token", Value: secretPass}},
	})
	if _, err := cl.CommandResult(ctx, [16]byte{53}, answerSecretCommand, ans); err != nil {
		t.Fatalf("request.answerSecret: %v", err)
	}
	got, err := os.ReadFile(f.app.secretPath(sidA, opened.GetRequestId(), "token"))
	if err != nil || string(got) != secretPass {
		t.Fatalf("secret file = %q, %v", got, err)
	}
	f.leaks(secretPass)

	// Guests and non-device peers are refused.
	if guestAllowedCommand(requestSecretCommand) {
		t.Fatal("guests must not be allowed request.secret")
	}
	if err := f.app.openSecretRequestCmd(ctx, state.Call{Payload: payload, Peer: keywire.Peer{Role: keywire.RoleOwner}}); !errors.As(err, &rej) || rej.Code != "forbidden" {
		t.Fatalf("non-device request.secret err = %v, want forbidden", err)
	}
}

func TestTurnShowPublicCommandAndReplay(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Uploads = t.TempDir() })
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	dir := t.TempDir()
	report := []byte("quarterly report")
	if err := os.WriteFile(filepath.Join(dir, "report.txt"), report, 0o600); err != nil {
		t.Fatal(err)
	}
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: dir})

	// No active turn: rejected as not_found.
	payload, _ := proto.Marshal(&apppb.ShowTurnFiles{Session: sidA, Paths: []string{"report.txt"}})
	_, err := cl.CommandResult(ctx, [16]byte{1}, fileShowCommand, payload)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "not_found" {
		t.Fatalf("inactive file.show err = %v, want not_found rejection", err)
	}

	// Start a turn so it is active, then call file.show and replay with the same command key.
	f.must("session.send", &apppb.SendMessage{SessionId: sidA, Text: "go"})
	<-f.agent.started
	defer func() {
		f.agent.release <- nil
		f.waitIdle(sidA)
	}()

	cmdID := [16]byte{2}
	first, err := cl.CommandResult(ctx, cmdID, fileShowCommand, payload)
	if err != nil {
		t.Fatalf("file.show: %v", err)
	}
	second, err := cl.CommandResult(ctx, cmdID, fileShowCommand, payload)
	if err != nil {
		t.Fatalf("file.show replay: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("file.show replay mismatch")
	}
	var res apppb.ShownTurnFiles
	if err := proto.Unmarshal(first, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.GetShown()) != 1 || res.GetShown()[0].GetName() != "report.txt" {
		t.Fatalf("shown = %v", res.GetShown())
	}
	if got := readBlob(t, f, res.GetShown()[0].GetBlob()); !bytes.Equal(got, report) {
		t.Fatalf("blob = %q, want %q", got, report)
	}

	// Non-device member/node peer is refused.
	if _, err := (turnShower{f.app}).Query(ctx, keywire.Peer{Role: keywire.RoleOwner}, payload); !errors.As(err, &rej) || rej.Code != "forbidden" {
		t.Fatalf("non-device file.show err = %v, want forbidden", err)
	}
}

func TestMessageSendAndWaitPublicCommands(t *testing.T) {
	f, _ := newMessagingFixture(t)
	cl1, cl2 := connectTwoMemberClients(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Send an ask from device 1 (its own identity, never impersonating a session) to sidB.
	askPayload, _ := proto.Marshal(&apppb.SendSessionMessage{
		To:    f.app.sessionURI(sidB),
		Text:  "reply with pong",
		Reply: true,
	})
	rawSent, err := cl1.CommandResult(ctx, [16]byte{11}, deliverCommand, askPayload)
	if err != nil {
		t.Fatalf("message.send: %v", err)
	}
	var sentRes apppb.MessageResult
	if err := proto.Unmarshal(rawSent, &sentRes); err != nil {
		t.Fatal(err)
	}
	if sentRes.GetStatus() != "working" || !strings.Contains(sentRes.GetMessage(), "/devices/") {
		t.Fatalf("message.send result = %+v, want working status with device message URI", &sentRes)
	}
	// sidA was not touched or impersonated.
	if len(f.session(sidA).GetAsks()) != 0 {
		t.Fatalf("sidA asks = %v, want empty", f.session(sidA).GetAsks())
	}

	// Wait for sidB to finish its turn and settle the ask.
	f.waitIdle(sidB)
	deadline := time.Now().Add(3 * time.Second)
	waitPayload, _ := proto.Marshal(&apppb.WaitMessages{
		Messages: []string{sentRes.GetMessage()},
	})

	// Another member device cannot see or take device 1's ask.
	rawOther, err := cl2.CommandResult(ctx, [16]byte{13}, waitCommand, waitPayload)
	if err != nil {
		t.Fatalf("other device message.wait: %v", err)
	}
	var otherWaited apppb.WaitedMessages
	if err := proto.Unmarshal(rawOther, &otherWaited); err != nil {
		t.Fatal(err)
	}
	if len(otherWaited.GetResults()) != 0 {
		t.Fatalf("other device saw asks = %+v, want empty", otherWaited.GetResults())
	}

	var waited apppb.WaitedMessages
	var firstWait []byte
	waitCmdID := [16]byte{12}
	for i := byte(0); ; i++ {
		waitCmdID = [16]byte{12, i}
		raw, err := cl1.CommandResult(ctx, waitCmdID, waitCommand, waitPayload)
		if err != nil {
			t.Fatalf("message.wait: %v", err)
		}
		waited.Reset()
		if err := proto.Unmarshal(raw, &waited); err != nil {
			t.Fatal(err)
		}
		if len(waited.GetResults()) == 1 && waited.GetResults()[0].GetStatus() == "replied" {
			firstWait = raw
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ask never settled: %+v", &waited)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if waited.GetResults()[0].GetReply() == "" {
		t.Fatalf("expected non-empty reply: %+v", waited.GetResults()[0])
	}
	// Replay of the settled message.wait command returns identical bytes.
	replayed, err := cl1.CommandResult(ctx, waitCmdID, waitCommand, waitPayload)
	if err != nil {
		t.Fatalf("message.wait replay: %v", err)
	}
	if !bytes.Equal(firstWait, replayed) {
		t.Fatalf("message.wait replay mismatch")
	}
}

// Rerunning device message.send under the same command key (e.g. after a
// timeout or crash before the outcome was recorded) must return the existing
// message instead of posting a second one.
func TestDeviceMessageSendIdempotentByCommandKey(t *testing.T) {
	f, _ := newMessagingFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	payload, _ := proto.Marshal(&apppb.SendSessionMessage{
		To:   f.app.sessionURI(sidB),
		Text: "deliver once",
	})
	peer := keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{42}}
	cmdID := [16]byte{21, 22, 23}

	firstBytes, err := f.app.deliverDevice(ctx, peer, cmdID, payload)
	if err != nil {
		t.Fatalf("first deliverDevice: %v", err)
	}
	secondBytes, err := f.app.deliverDevice(ctx, peer, cmdID, payload)
	if err != nil {
		t.Fatalf("second deliverDevice: %v", err)
	}
	var res1, res2 apppb.MessageResult
	if err := proto.Unmarshal(firstBytes, &res1); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(secondBytes, &res2); err != nil {
		t.Fatal(err)
	}
	if res1.GetMessage() == "" || res1.GetMessage() != res2.GetMessage() {
		t.Fatalf("message URI changed on rerun: %q vs %q", res1.GetMessage(), res2.GetMessage())
	}
	if got := len(f.rows(messages)); got != 1 {
		t.Fatalf("stored messages = %d, want 1", got)
	}
	if got := len(f.rows(inbox)); got != 1 {
		t.Fatalf("delivered inbox rows = %d, want 1", got)
	}
}

// A device ask whose reply arrives before the device ever calls message.wait
// must still be returned by an unnamed message.wait, and then cleared once
// taken.
func TestDeviceAskReplyReturnedByUnnamedWait(t *testing.T) {
	f, _ := newMessagingFixture(t)
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	askPayload, _ := proto.Marshal(&apppb.SendSessionMessage{
		To:    f.app.sessionURI(sidB),
		Text:  "reply with pong",
		Reply: true,
	})
	rawSent, err := cl.CommandResult(ctx, [16]byte{31}, deliverCommand, askPayload)
	if err != nil {
		t.Fatalf("message.send: %v", err)
	}
	var sent apppb.MessageResult
	if err := proto.Unmarshal(rawSent, &sent); err != nil {
		t.Fatal(err)
	}

	// Wait until sidB's turn finishes and settles the ask BEFORE the device
	// calls message.wait at all.
	f.waitIdle(sidB)
	deadline := time.Now().Add(3 * time.Second)
	for {
		var settled bool
		for _, raw := range f.rows(messages) {
			var m apppb.Message
			if proto.Unmarshal(raw, &m) == nil && m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_REPLIED {
				settled = true
				break
			}
		}
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ask did not settle")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Unnamed message.wait (no message ids) must return the settled reply.
	emptyWait, _ := proto.Marshal(&apppb.WaitMessages{})
	rawWaited, err := cl.CommandResult(ctx, [16]byte{32}, waitCommand, emptyWait)
	if err != nil {
		t.Fatalf("unnamed message.wait: %v", err)
	}
	var waited apppb.WaitedMessages
	if err := proto.Unmarshal(rawWaited, &waited); err != nil {
		t.Fatal(err)
	}
	if len(waited.GetResults()) != 1 || waited.GetResults()[0].GetMessage() != sent.GetMessage() ||
		waited.GetResults()[0].GetStatus() != "replied" || waited.GetResults()[0].GetReply() == "" {
		t.Fatalf("unnamed message.wait = %+v, want replied ask %s", waited.GetResults(), sent.GetMessage())
	}

	// Once taken, a subsequent unnamed message.wait returns empty.
	rawSecond, err := cl.CommandResult(ctx, [16]byte{33}, waitCommand, emptyWait)
	if err != nil {
		t.Fatalf("second unnamed message.wait: %v", err)
	}
	var second apppb.WaitedMessages
	if err := proto.Unmarshal(rawSecond, &second); err != nil {
		t.Fatal(err)
	}
	if len(second.GetResults()) != 0 {
		t.Fatalf("second unnamed message.wait = %+v, want empty", second.GetResults())
	}
}

func connectTwoMemberClients(t *testing.T, f *fixture) (*state.Client, *state.Client) {
	t.Helper()
	p := newNodePair(t)
	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	dial := func(name string) *state.Client {
		mk, _ := keywire.GenerateKeypair()
		if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: name, Expires: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
		if err != nil {
			t.Fatal(err)
		}
		dev, err := keywire.New(keywire.Config{
			Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
			Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = dev.Close() })
		cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for !dev.Connected(p.k1.Public) {
			if time.Now().After(deadline) {
				t.Fatalf("device %s did not connect", name)
			}
			time.Sleep(time.Millisecond)
		}
		return cl
	}
	return dial("phone-1"), dial("phone-2")
}

func TestBrowserPublicMethodsValidationAndAccess(t *testing.T) {
	f := newFixture(t)
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// browser.list returns empty list when no browser pages are open.
	rawTabs, err := cl.Query(ctx, browserListQuery, nil)
	if err != nil {
		t.Fatalf("browser.list: %v", err)
	}
	var tabs apppb.BrowserTabs
	if err := proto.Unmarshal(rawTabs, &tabs); err != nil {
		t.Fatal(err)
	}
	if len(tabs.GetTabs()) != 0 {
		t.Fatalf("tabs = %v, want empty", tabs.GetTabs())
	}

	// Unknown tab returns not_found across all new browser queries and commands.
	var fail *state.Failure
	var rej *state.Rejection
	for _, q := range []struct {
		name string
		msg  proto.Message
	}{
		{browserOutlineQuery, &apppb.BrowserOutlineRequest{Tab: "missing"}},
		{browserScreenshotQuery, &apppb.BrowserScreenshotRequest{Tab: "missing"}},
	} {
		b, _ := proto.Marshal(q.msg)
		if _, err := cl.Query(ctx, q.name, b); !errors.As(err, &fail) || fail.Code != "not_found" {
			t.Fatalf("%s missing tab err = %v, want not_found failure", q.name, err)
		}
	}
	for i, c := range []struct {
		name string
		msg  proto.Message
	}{
		{browserEvaluateCommand, &apppb.BrowserEvaluate{Tab: "missing", Expression: "1"}},
		{browserConsoleCommand, &apppb.BrowserConsoleRequest{Tab: "missing"}},
		{browserMediaCommand, &apppb.BrowserMediaRequest{Tab: "missing"}},
		{browserActQuery, &apppb.BrowserAct{Tab: "missing", Kind: &apppb.BrowserAct_Click{Click: &apppb.BrowserClick{
			Target: &apppb.BrowserTarget{Kind: &apppb.BrowserTarget_Point{Point: &apppb.BrowserPoint{X: 1, Y: 2}}},
		}}}},
	} {
		b, _ := proto.Marshal(c.msg)
		if _, err := cl.CommandResult(ctx, [16]byte{30, byte(i)}, c.name, b); !errors.As(err, &rej) || rej.Code != "not_found" {
			t.Fatalf("%s missing tab err = %v, want not_found", c.name, err)
		}
	}

	// Non-device (Node owner) peer is refused on every new browser handler.
	nodePeer := keywire.Peer{Role: keywire.RoleOwner}
	for _, fn := range []func() error{
		func() error { _, err := (browserLister{f.app.browse}).Query(ctx, nodePeer, nil); return err },
		func() error { _, err := (browserOutliner{f.app.browse}).Query(ctx, nodePeer, nil); return err },
		func() error { _, err := (browserScreenshotter{f.app.browse}).Query(ctx, nodePeer, nil); return err },
		func() error { _, err := (browserEvaluator{f.app.browse}).Query(ctx, nodePeer, nil); return err },
		func() error { _, err := (browserConsoler{f.app.browse}).Query(ctx, nodePeer, nil); return err },
		func() error { _, err := (browserMediar{f.app.browse}).Query(ctx, nodePeer, nil); return err },
	} {
		if err := fn(); !errors.As(err, &rej) || rej.Code != "forbidden" {
			t.Fatalf("non-device browser err = %v, want forbidden", err)
		}
	}
}

func TestBrowserPublicMethodsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Public</title><style>body{margin:0}button{position:fixed;left:10px;top:10px;width:120px;height:40px}</style><button onclick="document.title='clicked';console.log('hit')">Hit</button><label>Name <input id=n style="position:fixed;left:10px;top:70px;width:120px;height:30px"></label>`)
	}))
	defer site.Close()

	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// browser.open
	openPayload, _ := proto.Marshal(&apppb.BrowserOpen{Url: site.URL})
	rawTab, err := cl.CommandResult(ctx, [16]byte{40}, browserOpenQuery, openPayload)
	if err != nil {
		t.Fatalf("browser.open: %v", err)
	}
	var tab apppb.BrowserTab
	if err := proto.Unmarshal(rawTab, &tab); err != nil {
		t.Fatal(err)
	}

	// browser.list
	rawList, err := cl.Query(ctx, browserListQuery, nil)
	if err != nil {
		t.Fatalf("browser.list: %v", err)
	}
	var listed apppb.BrowserTabs
	if err := proto.Unmarshal(rawList, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.GetTabs()) != 1 || listed.GetTabs()[0].GetId() != tab.GetId() {
		t.Fatalf("browser.list = %v", listed.GetTabs())
	}

	// browser.outline
	outlineReq, _ := proto.Marshal(&apppb.BrowserOutlineRequest{Tab: tab.GetId()})
	rawOutline, err := cl.Query(ctx, browserOutlineQuery, outlineReq)
	if err != nil {
		t.Fatalf("browser.outline: %v", err)
	}
	var outline apppb.BrowserOutline
	if err := proto.Unmarshal(rawOutline, &outline); err != nil {
		t.Fatal(err)
	}
	if outline.GetTitle() != "Public" || !strings.Contains(outline.GetOutline(), `button "Hit"`) {
		t.Fatalf("browser.outline = %+v", &outline)
	}

	// browser.console start
	conStartReq, _ := proto.Marshal(&apppb.BrowserConsoleRequest{Tab: tab.GetId()})
	rawCon, err := cl.CommandResult(ctx, [16]byte{41}, browserConsoleCommand, conStartReq)
	if err != nil {
		t.Fatalf("browser.console start: %v", err)
	}
	var conStart apppb.BrowserConsoleResult
	if err := proto.Unmarshal(rawCon, &conStart); err != nil || !conStart.GetStarted() {
		t.Fatalf("browser.console start = %+v, %v", &conStart, err)
	}

	// browser.act click by point (40, 25 hits the fixed button) with outline: true
	clickReq, _ := proto.Marshal(&apppb.BrowserAct{
		Tab:     tab.GetId(),
		Outline: true,
		Kind: &apppb.BrowserAct_Click{Click: &apppb.BrowserClick{
			Target: &apppb.BrowserTarget{Kind: &apppb.BrowserTarget_Point{Point: &apppb.BrowserPoint{X: 40, Y: 25}}},
		}},
	})
	rawAfterClick, err := cl.CommandResult(ctx, [16]byte{42}, browserActQuery, clickReq)
	if err != nil {
		t.Fatalf("browser.act point click: %v", err)
	}
	var afterClick apppb.BrowserOutline
	if err := proto.Unmarshal(rawAfterClick, &afterClick); err != nil || afterClick.GetTitle() != "clicked" {
		t.Fatalf("after point click = %+v, %v", &afterClick, err)
	}

	// browser.evaluate
	evalReq, _ := proto.Marshal(&apppb.BrowserEvaluate{Tab: tab.GetId(), Expression: "document.title"})
	rawEval, err := cl.CommandResult(ctx, [16]byte{43}, browserEvaluateCommand, evalReq)
	if err != nil {
		t.Fatalf("browser.evaluate: %v", err)
	}
	var evalRes apppb.BrowserEvaluated
	if err := proto.Unmarshal(rawEval, &evalRes); err != nil || evalRes.GetValue() != `"clicked"` {
		t.Fatalf("browser.evaluate = %+v, %v", &evalRes, err)
	}

	// browser.screenshot
	shotReq, _ := proto.Marshal(&apppb.BrowserScreenshotRequest{Tab: tab.GetId()})
	rawShot, err := cl.Query(ctx, browserScreenshotQuery, shotReq)
	if err != nil {
		t.Fatalf("browser.screenshot: %v", err)
	}
	var shot apppb.BrowserScreenshot
	if err := proto.Unmarshal(rawShot, &shot); err != nil || len(shot.GetJpeg()) == 0 || shot.GetWidth() <= 0 || shot.GetHeight() <= 0 {
		t.Fatalf("browser.screenshot invalid: len=%d %dx%d err=%v", len(shot.GetJpeg()), shot.GetWidth(), shot.GetHeight(), err)
	}

	// browser.media clear
	mediaReq, _ := proto.Marshal(&apppb.BrowserMediaRequest{Tab: tab.GetId()})
	if _, err := cl.CommandResult(ctx, [16]byte{44}, browserMediaCommand, mediaReq); err != nil {
		t.Fatalf("browser.media: %v", err)
	}

	// browser.act close
	closeReq, _ := proto.Marshal(&apppb.BrowserAct{Tab: tab.GetId(), Kind: &apppb.BrowserAct_Close{Close: true}})
	if _, err := cl.CommandResult(ctx, [16]byte{45}, browserActQuery, closeReq); err != nil {
		t.Fatalf("browser.act close: %v", err)
	}
}
