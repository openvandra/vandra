package app

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAnAgentShowsTheUserItsFiles(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Uploads = t.TempDir() })
	dir := f.session(sidA).GetCwd()
	// The start of an MP4: its file type box.
	video := append([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), make([]byte, 64)...)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	sheet := []byte("PK\x03\x04 a spreadsheet's archive")
	for name, data := range map[string][]byte{"rec.mp4": video, "shot.png": picture.Bytes(), "sheet.xlsx": sheet, "fake.png": []byte("plain words")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := f.call(sidA, "file_show", map[string]any{"paths": []string{"rec.mp4", filepath.Join(dir, "shot.png"), "sheet.xlsx", "fake.png"}})
	shown, _ := got["shown"].([]any)
	if len(shown) != 4 {
		t.Fatalf("shown: %v", got)
	}
	want := []struct {
		name  string
		kinds []any
		data  []byte
	}{
		{"rec.mp4", []any{"video/mp4"}, video},
		{"shot.png", []any{"image/png"}, picture.Bytes()},
		// Any file shows, to download, typed by its name where the system
		// knows it, else by its bytes; one named a picture its bytes are
		// not is not told as one.
		{"sheet.xlsx", []any{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "application/zip"}, sheet},
		{"fake.png", []any{"application/octet-stream"}, []byte("plain words")},
	}
	for i, w := range want {
		s := shown[i].(map[string]any)
		if s["name"] != w.name || !slices.Contains(w.kinds, s["type"]) {
			t.Fatalf("shown %d: %v", i, s)
		}
		if data := readBlob(t, f, s["blob"].(string)); !bytes.Equal(data, w.data) {
			t.Fatalf("%s reads as %q", w.name, data)
		}
	}
	if s := shown[1].(map[string]any); s["width"] != float64(3) || s["height"] != float64(2) {
		t.Fatalf("the picture's size: %v", s)
	}

	// Only what was shown is read, and only under its own conversation.
	blob := shown[0].(map[string]any)["blob"].(string)
	for _, name := range []string{
		strings.TrimSuffix(blob, "/0") + "/4",
		strings.Replace(blob, sidA, sidB, 1),
	} {
		if r, ok, _ := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, name, nil); ok {
			_ = r.Close()
			t.Fatalf("%s reads", name)
		}
	}
	// Not a file at all: refused.
	for _, path := range []string{"missing.mp4", dir, "/dev/null"} {
		f.send(sidA, `call file_show {"paths":["`+path+`"]}`)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, "error:") {
			t.Fatalf("%s: %q", path, said)
		}
	}
}

// readBlob reads the image blob name as the State serves it: chunk by
// chunk, each checked against its hash.
func readBlob(t *testing.T, f *fixture, name string) []byte {
	t.Helper()
	r, ok, err := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, name, nil)
	if err != nil || !ok {
		t.Fatalf("%s: %v, %v", name, ok, err)
	}
	defer func() { _ = r.Close() }()
	var out bytes.Buffer
	if err := readChunks(r, func(chunk []byte) { out.Write(chunk) }); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Rerunning file.show under the same command key (e.g. after saving r.Shown
// but before the command outcome was recorded) must return the saved result
// without appending duplicate entries to the turn.
func TestTurnShowIdempotentByCommandKey(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Uploads = t.TempDir() })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte("quarterly report"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: dir})
	f.must("session.send", &apppb.SendMessage{SessionId: sidA, Text: "go"})
	<-f.agent.started
	defer func() {
		f.agent.release <- nil
		f.waitIdle(sidA)
	}()

	payload, _ := proto.Marshal(&apppb.ShowTurnFiles{Session: sidA, Paths: []string{"report.txt"}})
	peer := keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{55}}
	showKey := turnShowKey(peer.Key, [16]byte{5, 6, 7})

	first, err := f.app.showTurnPayload(f.ctx, peer, showKey, payload)
	if err != nil {
		t.Fatalf("first file.show: %v", err)
	}
	second, err := f.app.showTurnPayload(f.ctx, peer, showKey, payload)
	if err != nil {
		t.Fatalf("rerun file.show: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("rerun file.show result mismatch")
	}
	f.app.mu.Lock()
	shown := len(f.app.active[sidA].record.GetShown())
	f.app.mu.Unlock()
	if shown != 1 {
		t.Fatalf("turn.Shown length after rerun = %d, want 1", shown)
	}
}

// Internal I/O failures in showFile must return plain errors (not recorded
// *state.Rejection rejections) so a resend retries.
func TestTurnShowInternalIOErrorIsNotRejection(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "uploads-file")
	if err := os.WriteFile(notADir, []byte("block mkdir"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Uploads = notADir })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte("quarterly report"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: dir})
	f.must("session.send", &apppb.SendMessage{SessionId: sidA, Text: "go"})
	<-f.agent.started
	defer func() {
		f.agent.release <- nil
		f.waitIdle(sidA)
	}()

	payload, _ := proto.Marshal(&apppb.ShowTurnFiles{Session: sidA, Paths: []string{"report.txt"}})
	peer := keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{56}}
	_, err := f.app.showTurnPayload(f.ctx, peer, turnShowKey(peer.Key, [16]byte{8, 9}), payload)
	if err == nil {
		t.Fatal("expected internal I/O error from file.show")
	}
	var rej *state.Rejection
	if errors.As(err, &rej) {
		t.Fatalf("internal I/O error became recorded rejection: %v", rej)
	}
}
