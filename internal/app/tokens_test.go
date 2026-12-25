package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// newToken makes a token as a device does: the secret stays here, the
// Node gets its hash. It answers the token and what the Node kept.
func (f *fixture) newToken(level apppb.TokenLevel, scope *apppb.TokenScope, expires time.Duration) (string, *apppb.Token) {
	f.t.Helper()
	return f.makeToken(&apppb.CreateToken{Scope: scope, Level: level, ExpiresMs: time.Now().Add(expires).UnixMilli()})
}

// makeToken makes the token m asks for, its id, hash and name drawn here.
func (f *fixture) makeToken(m *apppb.CreateToken) (string, *apppb.Token) {
	f.t.Helper()
	var raw [tokenBytes]byte
	_, _ = rand.Read(raw[:])
	token := formatToken(raw)
	h := tokenHash(token)
	m.Id, m.Hash, m.Name = hex.EncodeToString(raw[:tokenIDBytes]), h[:], "ci"
	f.must("token.create", m)
	t, ok := f.app.liveToken(f.ctx, token)
	if !ok {
		f.t.Fatal("a token just made is not live")
	}
	return token, t
}

func networkScope() *apppb.TokenScope {
	return &apppb.TokenScope{Kind: &apppb.TokenScope_Network{Network: &apppb.TokenNetwork{}}}
}

// tokenVector is the token of the bytes 1, 8, 15, ... as both this Node
// and the web client make it (packages/app/src/tokens.test.ts).
const tokenVector = "vandra_05NIyzW5TfcRbHNUhiDYIWsH0jOmqaFlj7pEBISdXlmpeVjqLQIbMw0Rp4Y1"

func TestTokenFormatRefusesWhatIsNotAToken(t *testing.T) {
	var fixed [tokenBytes]byte
	for i := range fixed {
		fixed[i] = byte(i*7 + 1)
	}
	if got := formatToken(fixed); got != tokenVector {
		t.Fatalf("token of the vector's bytes = %s", got)
	}
	var raw [tokenBytes]byte
	_, _ = rand.Read(raw[:])
	tok := formatToken(raw)
	if len(tok) != tokenLen {
		t.Fatalf("token %q is %d long", tok, len(tok))
	}
	if id, ok := parseToken(tok); !ok || id != hex.EncodeToString(raw[:tokenIDBytes]) {
		t.Fatalf("parse = %q, %v", id, ok)
	}
	flipped := []byte(tok)
	flipped[len(tokenPrefix)+3] ^= 1
	for _, bad := range []string{"", tok[1:], "vandrx_" + tok[7:], tok + "0", string(flipped), tok[:len(tok)-1] + "!"} {
		if _, ok := parseToken(bad); ok {
			t.Errorf("parse(%q) accepted", bad)
		}
	}
}

func TestTokenCreateRefusesWhatItCannotKeep(t *testing.T) {
	f := newFixture(t)
	h := tokenHash("x")
	base := func() *apppb.CreateToken {
		return &apppb.CreateToken{Id: "0011223344556677", Hash: h[:], Name: "ci", Scope: networkScope(),
			Level: apppb.TokenLevel_TOKEN_LEVEL_READ, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()}
	}
	for name, change := range map[string]func(*apppb.CreateToken){
		"no expiry":   func(m *apppb.CreateToken) { m.ExpiresMs = 0 },
		"expired":     func(m *apppb.CreateToken) { m.ExpiresMs = time.Now().Add(-time.Minute).UnixMilli() },
		"past a year": func(m *apppb.CreateToken) { m.ExpiresMs = time.Now().Add(400 * 24 * time.Hour).UnixMilli() },
		"no scope":    func(m *apppb.CreateToken) { m.Scope = nil },
		"no level":    func(m *apppb.CreateToken) { m.Level = 0 },
		"bad id":      func(m *apppb.CreateToken) { m.Id = "XYZ" },
		"short hash":  func(m *apppb.CreateToken) { m.Hash = h[:8] },
		"unknown session": func(m *apppb.CreateToken) {
			m.Scope = &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: uri.NewID().String()}}
		},
		"relative dir": func(m *apppb.CreateToken) {
			m.Scope = &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: "src"}}}
		},
	} {
		m := base()
		change(m)
		if err := f.do("token.create", m); err == nil {
			t.Errorf("%s: kept", name)
		}
	}
	f.must("token.create", base())
	f.reject("invalid", "token.create", base())
	// The rest up to the bound are kept at once, as token.create keeps
	// each: made one call at a time they took seconds under load.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		ids := []string{base().GetId()}
		for i := 1; i < maxTokens; i++ {
			id := hex.EncodeToString([]byte{0, 0, 0, 0, 0, 0, byte(i >> 8), byte(i)})
			kept := &apppb.Token{Id: id, Name: "ci", Scope: networkScope(), Level: apppb.TokenLevel_TOKEN_LEVEL_READ,
				CreatedMs: time.Now().UnixMilli(), ExpiresMs: time.Now().Add(time.Hour).UnixMilli()}
			if err := tx.Put(tokenHashes, id, h[:]); err != nil {
				return err
			}
			if err := putMessage(tx, tokens, id, kept); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return saveIDs(tx, tokens, ids)
	}); err != nil {
		t.Fatal(err)
	}
	m := base()
	m.Id = "ffffffffffffffff"
	f.reject("full", "token.create", m)
	for id, row := range f.rows(tokens) {
		if len(row) == 0 || bytes.Contains(row, h[:]) {
			t.Fatalf("token %s row holds its hash", id)
		}
	}
}

// A token's call is authorized from the catalogue: TOKEN declared, its
// level reached, the token still kept. Its identity comes from the call's
// context, which only the Node's HTTP API sets.
func TestAuthorizeATokenCall(t *testing.T) {
	f := newFixture(t)
	_, msg := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	peer := keywire.Peer{Key: tokenPeerKey(msg.GetId())}
	ctx := withToken(f.ctx, msg)
	ask := func(ctx context.Context, peer keywire.Peer, kind state.Kind, name string) error {
		return f.app.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: kind, Name: name})
	}
	for _, c := range []struct {
		kind  state.Kind
		name  string
		allow bool
	}{
		{state.KindQuery, "session.read", true},
		{state.KindCommand, "session.send", true},
		{state.KindCommand, "turn.cancel", true},
		// Above its level.
		{state.KindCommand, "session.create", false},
		{state.KindCommand, "request.answer", false},
		// Not open to tokens at all.
		{state.KindCommand, "message.send", false},
		{state.KindCommand, "command.stop", false},
		{state.KindCommand, "token.create", false},
		{state.KindCommand, "device.revoke", false},
		{state.KindQuery, "browser.list", false},
		{state.KindOpenChannel, "terminal.view", false},
		{state.KindSubscribe, "sessions", false},
	} {
		if err := ask(ctx, peer, c.kind, c.name); (err == nil) != c.allow {
			t.Errorf("%s by a MESSAGE token: %v, want allowed %v", c.name, err, c.allow)
		}
	}
	// The same key without the token in its context, or the token for
	// another key, is no token's call.
	if err := ask(f.ctx, peer, state.KindQuery, "session.read"); err == nil {
		t.Error("a token's key alone was let in")
	}
	if err := ask(ctx, keywire.Peer{Key: tokenPeerKey("0000000000000000")}, state.KindQuery, "session.read"); err == nil {
		t.Error("a token was taken for another key")
	}
	if err := ask(ctx, keywire.Peer{Key: peer.Key, Role: keywire.RoleMember}, state.KindCommand, "token.create"); err != nil {
		// A member device's own request with a token in context stays the device's.
		t.Errorf("a device's request was taken for a token's: %v", err)
	}
	f.must("token.revoke", &apppb.RevokeToken{Id: msg.GetId()})
	if err := ask(ctx, peer, state.KindQuery, "session.read"); err == nil {
		t.Error("a revoked token was let in")
	}
}

func TestATokenLapsesAndIsKnownOnlyByItsSecret(t *testing.T) {
	f := newFixture(t)
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	// The same id with another secret: in form, checksum right.
	raw, _ := hex.DecodeString(kept.GetId())
	var forged [tokenBytes]byte
	copy(forged[:], raw)
	if _, ok := f.app.liveToken(f.ctx, formatToken(forged)); ok {
		t.Error("a forged secret was taken")
	}
	last := "0"
	if token[len(token)-1] == '0' {
		last = "1"
	}
	if _, ok := f.app.liveToken(f.ctx, token[:len(token)-1]+last); ok {
		t.Error("a token with a wrong checksum was taken")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		kept.ExpiresMs = time.Now().Add(-time.Second).UnixMilli()
		return putMessage(tx, tokens, kept.GetId(), kept)
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.app.liveToken(f.ctx, token); ok {
		t.Error("an expired token was taken")
	}
	if err := f.app.Authorize(withToken(f.ctx, kept), state.AuthRequest{Peer: keywire.Peer{Key: tokenPeerKey(kept.GetId())}, Kind: state.KindQuery, Name: "session.read"}); err == nil {
		t.Error("an expired token's call was let in")
	}
}

// What a token's request names must be within its scope; another Node's
// session it may only read, and only with the Network's scope.
func TestTokenScope(t *testing.T) {
	other := keywire.NodeID{2}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Nodes = &testNodes{network: keywire.NetworkID{1}, self: keywire.NodeID{1}, other: NodeInfo{ID: other}, down: true}
	})
	root := realDir(t.TempDir())
	proj, elsewhere := filepath.Join(root, "proj"), filepath.Join(root, "elsewhere")
	for _, d := range []string{proj, filepath.Join(proj, "sub"), elsewhere} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	in, deep, out := uri.NewID().String(), uri.NewID().String(), uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: in, Cwd: proj, Agent: "gate"})
	f.must("session.create", &apppb.CreateSession{Id: deep, Cwd: filepath.Join(proj, "sub"), Agent: "gate"})
	f.must("session.create", &apppb.CreateSession{Id: out, Cwd: elsewhere, Agent: "gate"})
	remote := uri.URI{Kind: uri.KindSession, Network: uri.Network(keywire.NetworkID{1}), Node: uri.ID(other), Session: uri.NewID()}.String()
	here := f.app.sessionURI(out)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, requests, "outside", &apppb.Request{Id: "outside", SessionId: out,
			Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash"}}})
	}); err != nil {
		t.Fatal(err)
	}

	// Scopes as token.create keeps them, of this Node and of another:
	// another's reaches nothing here.
	self, there := f.app.selfID(), uri.ID(other).String()
	scopes := map[string]*apppb.TokenScope{
		"network":       networkScope(),
		"node":          {Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{Node: self}}},
		"project":       {Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Node: self, Dir: proj}}},
		"session":       {Kind: &apppb.TokenScope_Session{Session: f.app.sessionURI(in)}},
		"other node":    {Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{Node: there}}},
		"other project": {Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Node: there, Dir: proj}}},
		"other session": {Kind: &apppb.TokenScope_Session{Session: remote}},
	}
	read := func(s string) (string, proto.Message) { return "session.read", &apppb.ReadSession{Id: s} }
	send := func(s string) (string, proto.Message) {
		return "session.send", &apppb.SendMessage{SessionId: s, Text: "hi"}
	}
	for _, c := range []struct {
		label   string
		req     func() (string, proto.Message)
		allowed string
		code    string
	}{
		{"read in", func() (string, proto.Message) { return read(in) }, "network node project session", "forbidden"},
		{"read deeper in the project", func() (string, proto.Message) { return read(deep) }, "network node project", "forbidden"},
		{"read out", func() (string, proto.Message) { return read(out) }, "network node", "forbidden"},
		{"read out by URI", func() (string, proto.Message) { return read(here) }, "network node", "forbidden"},
		// Another Node's session is made there (callMethodAsToken).
		{"read another Node's", func() (string, proto.Message) { return read(remote) }, "", "invalid"},
		{"send out", func() (string, proto.Message) { return send(out) }, "network node", "forbidden"},
		{"create in the project", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Cwd: filepath.Join(proj, "sub"), Agent: "gate"}
		}, "network node project", "forbidden"},
		{"create elsewhere", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Cwd: elsewhere, Agent: "gate"}
		}, "network node", "forbidden"},
		{"create with no directory", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Agent: "gate"}
		}, "network node", "forbidden"},
		{"copy one out", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Copy: out}
		}, "network node", "forbidden"},
		{"copy one in", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Copy: in}
		}, "network node project", "forbidden"},
		{"copy one in under a parent", func() (string, proto.Message) {
			return "session.create", &apppb.CreateSession{Copy: in, Parent: f.app.sessionURI(out), Prompt: "go"}
		}, "network node", "forbidden"},
		{"answer a missing request", func() (string, proto.Message) {
			return "request.answer", &apppb.AnswerRequest{RequestId: "missing", OptionId: "allow"}
		}, "", "not_found"},
		{"answer a request outside the project", func() (string, proto.Message) {
			return "request.answer", &apppb.AnswerRequest{RequestId: "outside", OptionId: "allow"}
		}, "network node", "not_found"},
		{"search", func() (string, proto.Message) { return "session.search", &apppb.Search{Text: "x"} }, "network node project", "forbidden"},
	} {
		for who, scope := range scopes {
			tok := &apppb.Token{Id: "0011223344556677", Scope: scope, Level: apppb.TokenLevel_TOKEN_LEVEL_CONTROL}
			name, msg := c.req()
			m, _ := api.Node.Method(name)
			_, err := f.app.authorizeTokenScope(f.ctx, tok, m, mustMarshal(msg))
			want := false
			for _, w := range strings.Fields(c.allowed) {
				want = want || w == who
			}
			if (err == nil) != want {
				t.Errorf("%s with a %s token: %v, want allowed %v", c.label, who, err, want)
				continue
			}
			var te *tokenError
			if err != nil && (!errors.As(err, &te) || te.code != c.code) {
				t.Errorf("%s with a %s token: %v, want %s", c.label, who, err, c.code)
			}
		}
	}
	// What session.list answers a token keeps to its scope, and fills its
	// limit from what the scope reaches: a project's token asking for 2
	// gets its project's 2 sessions however many others are newer.
	for range 3 {
		f.must("session.create", &apppb.CreateSession{Id: uri.NewID().String(), Cwd: elsewhere, Agent: "gate"})
	}
	tok := &apppb.Token{Id: "0011223344556677", Scope: scopes["project"]}
	answer, err := sessionLister{f.app}.Query(withToken(f.ctx, tok), keywire.Peer{Key: tokenPeerKey(tok.GetId())}, mustMarshal(&apppb.ListSessions{Limit: 2}))
	if err != nil {
		t.Fatal(err)
	}
	var l apppb.ListedSessions
	_ = proto.Unmarshal(answer, &l)
	if len(l.GetSessions()) != 2 || l.GetPartial() {
		t.Fatalf("a project's token lists %d sessions, partial %v; want its 2 and no more", len(l.GetSessions()), l.GetPartial())
	}
	for _, s := range l.GetSessions() {
		if s.GetId() != in && s.GetId() != deep {
			t.Fatalf("a project's token lists %s, of another project", s.GetId())
		}
	}
}

// A token's calls and streams are bounded, and revoking it ends them.
func TestTokenCallsAreBoundedAndEndWithTheToken(t *testing.T) {
	c := newTokenCalls()
	var dones []func()
	ctx, cancel := context.WithCancel(t.Context())
	for range maxTokenCalls {
		done, ok := c.begin("a", false, cancel)
		if !ok {
			t.Fatal("a call within the bound was refused")
		}
		dones = append(dones, done)
	}
	if _, ok := c.begin("a", false, cancel); ok {
		t.Fatal("a call past the token's bound was let in")
	}
	if _, ok := c.begin("b", false, cancel); !ok {
		t.Fatal("another token was held to this one's bound")
	}
	c.end("a")
	if ctx.Err() == nil {
		t.Fatal("revoking left the token's calls running")
	}
	for _, done := range dones {
		done()
		done()
	}
	if _, ok := c.begin("a", false, func() {}); !ok {
		t.Fatal("ended calls still count")
	}
}

// A token answers only what a session's agent asks for its own turn:
// never the Node's own asks, which are the user's, though the asking
// session is in its scope. A consent request names one session and acts
// on another.
func TestATokenAnswersOnlyItsSessionsAgentsOwnRequests(t *testing.T) {
	f := newFixture(t)
	in := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: in, Cwd: realDir(t.TempDir()), Agent: "gate"})
	reqs := map[string]*apppb.Request{
		"agent":   {Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash"}}},
		"consent": {Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "session_archive", Node: true}}},
		"start":   {Kind: &apppb.Request_Start{Start: &apppb.StartRequest{}}},
		"secret":  {Kind: &apppb.Request_Secret{Secret: &apppb.SecretRequest{}}},
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for id, r := range reqs {
			r.Id, r.SessionId = id, in
			if err := putMessage(tx, requests, id, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tok := &apppb.Token{Id: "0011223344556677", Level: apppb.TokenLevel_TOKEN_LEVEL_CONTROL,
		Scope: &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: f.app.sessionURI(in)}}}
	m, _ := api.Node.Method("request.answer")
	for id := range reqs {
		_, err := f.app.authorizeTokenScope(f.ctx, tok, m, mustMarshal(&apppb.AnswerRequest{RequestId: id, OptionId: "allow"}))
		if (err == nil) != (id == "agent") {
			t.Errorf("answering the %s request: %v", id, err)
		}
	}
	// Nor does it answer with a setting of the Node's, or a start of its
	// own, even to the agent's own request.
	for label, a := range map[string]*apppb.AnswerRequest{
		"remember": {RequestId: "agent", OptionId: "allow", Remember: true},
		"a start":  {RequestId: "agent", Start: &apppb.StartChoice{Node: "elsewhere", Cwd: "/"}},
	} {
		if _, err := f.app.authorizeTokenScope(f.ctx, tok, m, mustMarshal(a)); err == nil {
			t.Errorf("answering with %s was let through", label)
		}
	}
}

// A token ends with the device that made it: at once, as the roster no
// longer has the device, and its record goes when the device leaves the
// list.
func TestATokenEndsWithItsDevice(t *testing.T) {
	f := newFixture(t)
	devices := newFakeDevices()
	maker := keywire.Peer{Role: keywire.RoleMember}.Key.String()
	devices.stand(maker, "member")
	f.app.Devices = devices
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: maker, Name: "phone"}}); err != nil {
		t.Fatal(err)
	}
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	devices.stand(maker, "")
	if _, ok := f.app.liveToken(f.ctx, token); ok {
		t.Fatal("a token outlived the device that made it")
	}
	if err := f.app.SetDevices(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.rows(tokens)[kept.GetId()]; ok {
		t.Fatal("a removed device's token is still listed")
	}
}
