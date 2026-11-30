package app_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/fakeagent"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const sessionID = "sessionaaaaaaaaaaaaaaaaaaa"

var member = keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{5}}

type tokenCall struct {
	id      [16]byte
	key     []byte
	grant   []byte
	expires time.Time
}
type fakeShareTokens struct {
	mu        sync.Mutex
	invites   []tokenCall
	closed    [][16]byte
	verified  keywire.Token
	verifyErr error
}

func (f *fakeShareTokens) SignInvite(id [16]byte, key ed25519.PublicKey, grant []byte, expires time.Time) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invites = append(f.invites, tokenCall{id, bytes.Clone(key), bytes.Clone(grant), expires})
	return id[:], nil
}
func (f *fakeShareTokens) SignShare(id [16]byte, _ keywire.Grantee, _ []byte, _ time.Time) ([]byte, error) {
	return append([]byte("signed:"), id[:]...), nil
}
func (f *fakeShareTokens) VerifyToken(_ []byte, _ keywire.NetworkID, _ time.Time) (keywire.Token, error) {
	return f.verified, f.verifyErr
}
func (f *fakeShareTokens) CloseGuests(id [16]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
}

type shareNetwork struct{}

func (shareNetwork) NetworkName() string { return "Synthetic Network" }
func (shareNetwork) ShareReach() app.ShareReach {
	return app.ShareReach{Network: keywire.NetworkID{1}, NodeKey: keywire.Key{2}}
}

type shareFixture struct {
	app.ShareTest
	tokens *fakeShareTokens
	agent  fakeagent.Agent
	ctx    context.Context
}

func sharing(t *testing.T) shareFixture {
	t.Helper()
	agent := fakeagent.Agent{Dir: t.TempDir()}
	h := app.NewShareTest(agent)
	tokens := &fakeShareTokens{}
	h.App.ShareTokens = tokens
	h.App.CloseGuestsAtOnce()
	h.App.VerifyShareToken = tokens.VerifyToken
	h.App.ShareNetwork = shareNetwork{}
	h.App.Uploads = t.TempDir()
	ctx := t.Context()
	must(t, h.Put(ctx, "sessions", sessionID, &apppb.Session{Id: sessionID, Title: "A session", Agent: "fake", Cwd: t.TempDir(), Permission: "full", State: apppb.SessionState_SESSION_STATE_IDLE}))
	return shareFixture{h, tokens, agent, ctx}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func refused(t *testing.T, code string, err error) {
	t.Helper()
	if code == "refused" {
		if !errors.Is(err, keywire.ErrRefused) {
			t.Fatalf("got %v, want keywire.ErrRefused", err)
		}
		return
	}
	var rejection *state.Rejection
	if !errors.As(err, &rejection) || rejection.Code != code {
		t.Fatalf("got %v, want rejection %s", err, code)
	}
}
func whole(level apppb.ShareLevel) *apppb.CreateInvite {
	return &apppb.CreateInvite{Session: sessionID, Level: level, InviteKey: bytes.Repeat([]byte{3}, 32), Scope: &apppb.CreateInvite_Whole{Whole: &apppb.Whole{}}}
}
func (f shareFixture) invite(t *testing.T, q *apppb.CreateInvite) (tokenCall, keywire.Peer) {
	t.Helper()
	_, err := f.Query(f.ctx, member, "share.invite", q)
	must(t, err)
	c := f.tokens.invites[len(f.tokens.invites)-1]
	p := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key{7}, Guest: &keywire.GuestPeer{Share: c.id, Network: keywire.NetworkID{9}, Grant: c.grant}}
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee(), Device: p.Key})
	must(t, err)
	return c, p
}
func (f shareFixture) command(peer keywire.Peer, name string, m proto.Message) error {
	b, _ := proto.Marshal(m)
	return f.Command(f.ctx, peer, name, &apppb.ShareCommand{Share: peer.Guest.Share[:], Command: b})
}
func (f shareFixture) queue(t *testing.T) []*apppb.QueuedMessage {
	t.Helper()
	q, _, err := f.Queue(f.ctx, sessionID)
	must(t, err)
	return q
}
func (f shareFixture) starting(t *testing.T) *apppb.QueuedMessage {
	t.Helper()
	_, s, err := f.Queue(f.ctx, sessionID)
	must(t, err)
	return s
}
func prefix(p keywire.Peer) string { return "share/" + hex.EncodeToString(p.Guest.Share[:]) }
func (f shareFixture) rows(t *testing.T, collection string) []state.Row {
	t.Helper()
	p, err := f.Server.Read(f.ctx, collection, 0, 20000, 32<<20)
	must(t, err)
	return p.Rows
}
func liveRows(rows []state.Row) []state.Row {
	var live []state.Row
	for _, e := range rows {
		if !e.Deleted {
			live = append(live, e)
		}
	}
	return live
}

func writeTranscript(t *testing.T, f shareFixture, text string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(f.agent.Dir, sessionID+".jsonl"), []byte(text), 0o600))
}

// A guest's file whose upload was cut off once whole, its size not a
// whole number of chunks, is kept as sent when written again: its last
// chunk once, named and hashed as its bytes, and no room left held.
func TestAGuestFileResumedWholeIsKeptAsSent(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	sink, err := f.GuestBlobSink(f.ctx, p, prefix(p)+"/upload")
	must(t, err)
	data := make([]byte, app.UploadChunk+77)
	for i := range data {
		data[i] = byte(i * 31)
	}
	must(t, app.AbortWholeUpload(f.App, data))
	name, err := sink.WriteBlob(f.ctx, p, "", data)
	must(t, err)
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	if name != prefix(p)+"/upload/"+id {
		t.Fatalf("named %s, want the file kept, %s", name, id)
	}
	if kept, err := os.ReadFile(filepath.Join(f.App.Uploads, id)); err != nil || !bytes.Equal(kept, data) {
		t.Fatalf("kept %d bytes, want %d: %v", len(kept), len(data), err)
	}
	want := sha256.Sum256(data[:app.UploadChunk])
	last := sha256.Sum256(data[app.UploadChunk:])
	if h, err := os.ReadFile(filepath.Join(f.App.Uploads, "hashes", id)); err != nil || !bytes.Equal(h, append(want[:], last[:]...)) {
		t.Fatalf("hash list %x: %v", h, err)
	}
	if room, writing := app.UploadsHeld(f.App); room != 0 || writing != 0 {
		t.Fatalf("still held: %d bytes by %d uploads", room, writing)
	}
	must(t, f.command(p, "share.send", &apppb.SendMessage{Text: "attached", Attachments: []*apppb.Attachment{{Blob: name, Name: "f.bin"}}}))
}
