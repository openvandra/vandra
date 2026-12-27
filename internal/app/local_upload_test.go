package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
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

type triggerReader struct {
	r         io.Reader
	after     int
	read      int
	fired     bool
	onTrigger func()
}

func (tr *triggerReader) Read(p []byte) (int, error) {
	n, err := tr.r.Read(p)
	tr.read += n
	if !tr.fired && tr.read >= tr.after {
		tr.fired = true
		tr.onTrigger()
	}
	return n, err
}

func TestUploadAsDeviceRevokedMidUploadDiscardsPartial(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = uploadsDir
	})

	// Two chunks: revoke the device immediately after the first chunk is read.
	data := bytes.Repeat([]byte("a"), UploadChunkSize()+32)
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	reader := &triggerReader{
		r:     bytes.NewReader(data),
		after: UploadChunkSize(),
		onTrigger: func() {
			d.stand(member.String(), "")
		},
	}
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, reader)
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("revoked mid-upload = (%q, %v), want forbidden error", blob, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(uploadsDir, "partial")); len(entries) != 0 {
		t.Fatalf("partial files left behind after revocation: %v", entries)
	}
	if entries, _ := os.ReadDir(uploadsDir); len(entries) > 0 {
		for _, e := range entries {
			if validUpload(e.Name()) {
				t.Fatalf("blob %s published despite revocation", e.Name())
			}
		}
	}
}

type revokeThenShortReader struct {
	r         io.Reader
	after     int
	read      int
	fired     bool
	onTrigger func()
}

func (tr *revokeThenShortReader) Read(p []byte) (int, error) {
	if tr.read >= tr.after {
		if !tr.fired {
			tr.fired = true
			tr.onTrigger()
		}
		return 0, io.ErrUnexpectedEOF
	}
	want := min(len(p), tr.after-tr.read)
	n, err := tr.r.Read(p[:want])
	tr.read += n
	return n, err
}

func TestUploadAsDeviceRevokedBeforeShortReadDiscardsPartial(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = uploadsDir
	})

	// Two chunks: chunk 1 writes cleanly, then while reading chunk 2 the device
	// is revoked and the stream cuts short inside io.ReadFull. No partial or
	// state file may remain.
	data := bytes.Repeat([]byte("b"), UploadChunkSize()+32)
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	reader := &revokeThenShortReader{
		r:     bytes.NewReader(data),
		after: UploadChunkSize(),
		onTrigger: func() {
			d.stand(member.String(), "")
		},
	}
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, reader)
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("revoked short-read = (%q, %v), want forbidden error", blob, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(uploadsDir, "partial")); len(entries) != 0 {
		t.Fatalf("partial files left behind after revoked short-read: %v", entries)
	}
}

func TestUploadAsDeviceRevokedDuringCommitSyncDiscardsPartial(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = uploadsDir
		a.uploadUse.afterSync = func() {
			d.stand(member.String(), "")
		}
	})

	data := []byte("revoked right after sync before publish")
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, bytes.NewReader(data))
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("revoked after sync = (%q, %v), want forbidden error", blob, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(uploadsDir, "partial")); len(entries) != 0 {
		t.Fatalf("partial files left behind after commit-sync revocation: %v", entries)
	}
	if entries, _ := os.ReadDir(uploadsDir); len(entries) > 0 {
		for _, e := range entries {
			if validUpload(e.Name()) {
				t.Fatalf("blob %s published despite commit-sync revocation", e.Name())
			}
		}
	}
}

func TestUploadAsDeviceRevokedDuringAbortCheckpointDiscardsPartial(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	var revokedWhileOwned bool
	var f *fixture
	f = newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = uploadsDir
		a.uploadUse.afterCheckpoint = func() {
			a.uploadUse.mu.Lock()
			revokedWhileOwned = len(a.uploadUse.writing) == 1
			a.uploadUse.mu.Unlock()
			d.stand(member.String(), "")
		}
	})

	// Two chunks: chunk 1 writes cleanly, chunk 2 cuts short while the device
	// is still authorized so abort enters checkpoint(). Revocation happens
	// after Sync() inside checkpoint() before ownership is released.
	data := bytes.Repeat([]byte("c"), UploadChunkSize()+32)
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	reader := &revokeThenShortReader{
		r:         bytes.NewReader(data),
		after:     UploadChunkSize(),
		onTrigger: func() {},
	}
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, reader)
	if !revokedWhileOwned {
		t.Fatal("expected upload ownership to still be held during checkpoint sync")
	}
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("revoked during abort checkpoint = (%q, %v), want forbidden error", blob, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(uploadsDir, "partial")); len(entries) != 0 {
		t.Fatalf("partial or state files left behind after checkpoint revocation: %v", entries)
	}
}

func TestUploadAsDeviceRevokedWhileWaitingForPublishLockDiscardsPartial(t *testing.T) {
	d := newFakeDevices()
	member := peerOf(1, keywire.RoleMember).Key
	d.stand(member.String(), "member")
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	locked := make(chan struct{})
	readyToRevoke := make(chan struct{})
	revoked := make(chan struct{})
	unlocked := make(chan struct{})

	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Devices = d
		a.Uploads = uploadsDir
		a.uploadUse.afterSync = func() {
			go func() {
				a.uploadUse.mu.Lock()
				close(locked)
				<-readyToRevoke
				d.stand(member.String(), "")
				close(revoked)
				a.uploadUse.mu.Unlock()
				close(unlocked)
			}()
			<-locked
		}
		a.uploadUse.beforePublishLock = func() {
			close(readyToRevoke)
			<-revoked
		}
	})

	data := []byte("revoked while waiting for upload store lock before publish")
	digest, _, err := state.HashBlob(f.ctx, bytes.NewReader(data), uint64(len(data)), UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	blob, err := f.app.UploadAsDevice(f.ctx, member, uint64(len(data)), digest, bytes.NewReader(data))
	<-unlocked
	if err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
		t.Fatalf("revoked while waiting for store lock = (%q, %v), want forbidden error", blob, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(uploadsDir, "partial")); len(entries) != 0 {
		t.Fatalf("partial or state files left behind after publish-lock revocation: %v", entries)
	}
	if entries, _ := os.ReadDir(uploadsDir); len(entries) > 0 {
		for _, e := range entries {
			if validUpload(e.Name()) {
				t.Fatalf("blob %s published despite revocation while waiting for store lock", e.Name())
			}
		}
	}
}
