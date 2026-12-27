package app

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestUploadAsDeviceAuthorizedAndValidated(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	unpaired := peerOf(2, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = filepath.Join(t.TempDir(), "uploads")
	})

	data := []byte("synthetic upload bytes")
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}

	// Unpaired device is refused before writing.
	if _, err := f.app.UploadAsDevice(f.ctx, unpaired, uint64(len(data)), digest, bytes.NewReader(data)); err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("unpaired upload = %v", err)
	}

	// Wrong digest is rejected and aborted.
	badDigest := digest
	badDigest[0] ^= 0xff
	if _, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), badDigest, bytes.NewReader(data)); err == nil || !strings.HasPrefix(err.Error(), "invalid:") {
		t.Fatalf("bad digest = %v", err)
	}

	// Truncated stream is rejected and aborted.
	if _, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, bytes.NewReader(data[:4])); err == nil || !strings.HasPrefix(err.Error(), "invalid:") {
		t.Fatalf("truncated stream = %v", err)
	}

	// Authorized permanent member succeeds and can attach the blob via session.createWithFiles.
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, bytes.NewReader(data))
	if err != nil || !strings.HasPrefix(blob, uploadPrefix) {
		t.Fatalf("upload = %q, %v", blob, err)
	}
	req, _ := json.Marshal(map[string]any{
		"session":     map[string]any{"agent": "gate", "cwd": t.TempDir(), "prompt": "check file"},
		"attachments": []map[string]any{{"blob": blob, "name": "note.txt"}},
	})
	out, err := f.app.CallAsDevice(f.ctx, member, "session.createWithFiles", req)
	if err != nil {
		t.Fatalf("createWithFiles: %v", err)
	}
	var created struct{ ID string }
	if err := json.Unmarshal(out, &created); err != nil || created.ID == "" {
		t.Fatalf("created = %s (%v)", out, err)
	}
	f.started("check file\n\n[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(blob, uploadPrefix), "note.txt") + "]")
	f.agent.release <- nil
	f.waitIdle(created.ID)
}

type askAgent struct {
	*gate
	ready   chan struct{}
	proceed chan struct{}
	done    chan struct{}
}

func (a *askAgent) Turn(ctx context.Context, _ SessionRef, _ Prompt, out Output) error {
	close(a.ready)
	<-a.proceed
	_, err := out.Ask(ctx, &apppb.Request{
		Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool:  "Bash",
			Title: "Run tests",
			Input: `{"command":"go test"}`,
			Options: []*apppb.Option{
				{Id: "allow", Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
				{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			},
		}},
	})
	close(a.done)
	return err
}

func TestFollowWakesImmediatelyOnRequestOpened(t *testing.T) {
	ask := &askAgent{ready: make(chan struct{}), proceed: make(chan struct{}), done: make(chan struct{})}
	f := newFixtureWith(t, func(g *gate) Agent { ask.gate = g; return ask })
	create(f)

	// Start the turn and wait until it is already running and paused before asking.
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "run"})
	<-ask.ready
	b0, err := f.app.followSession(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.FollowSession{Id: sid}))
	if err != nil {
		t.Fatal(err)
	}
	var cur apppb.SessionFollowed
	if err := proto.Unmarshal(b0, &cur); err != nil {
		t.Fatal(err)
	}
	if !cur.GetRunning() {
		t.Fatal("expected running turn")
	}

	// Start a 60s live follow from the current cursor while the turn is running and quiet.
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := f.app.followSession(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.FollowSession{
			Id:     sid,
			Cursor: cur.GetCursor(),
			Wait:   60,
		}))
		done <- err
	}()
	deadline := time.After(5 * time.Second)
	for {
		f.app.followWaits.mu.Lock()
		n := f.app.followWaits.n
		f.app.followWaits.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("follow returned before request.opened: err=%v cursor=%q", err, cur.GetCursor())
		case <-deadline:
			t.Fatal("follow never registered a waiter")
		case <-time.After(time.Millisecond):
		}
	}
	// Release the agent so ONLY request.opened fires (running stays true, no new transcript item).
	close(ask.proceed)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("follow took too long to wake on request.opened: %v", time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("follow did not wake on request.opened")
	}
	f.must("request.answer", answer(f.pending().GetId(), "deny", ""))
	<-ask.done
	f.waitIdle(sid)
}
