package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// pngHead starts a PNG, enough for the Node to know one.
var pngHead = []byte("\x89PNG\r\n\x1a\n0000IHDR")

func newUploadFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.app.Uploads = filepath.Join(t.TempDir(), "uploads")
	return f
}

func (f *fixture) upload(data []byte) string {
	f.t.Helper()
	name, err := f.app.keepUpload(context.Background(), data)
	if err != nil {
		f.t.Fatal(err)
	}
	return name
}

func TestFilesSentReachTheAgentUnderTheirNames(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	shot, notes := f.upload(pngHead), f.upload([]byte("plant pears"))
	if f.upload(pngHead) != shot {
		t.Fatal("the same bytes were named twice")
	}
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "look", Attachments: []*apppb.Attachment{
		{Blob: shot, Name: "shot.png", MediaType: "text/lies"}, {Blob: notes, Name: "notes.txt"},
	}})
	f.started("look\n\n[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(shot, uploadPrefix), "shot.png") +
		"]\n[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(notes, uploadPrefix), "notes.txt") + "]")
	f.agent.release <- nil
	f.waitIdle(sid)
	got := f.agent.files
	if len(got) != 2 || got[0].MediaType != "image/png" || got[0].Size != int64(len(pngHead)) ||
		got[1].MediaType != "text/plain; charset=utf-8" {
		t.Fatalf("files %+v", got)
	}
	if b, err := os.ReadFile(got[1].Path); err != nil || string(b) != "plant pears" {
		t.Fatalf("%s: %q %v", got[1].Path, b, err)
	}
	// Files alone are a message.
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: notes, Name: "again.txt"}}})
	f.started("[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(notes, uploadPrefix), "again.txt") + "]")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFilesWaitInTheQueueWithTheirMessage(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	notes := f.upload([]byte("plant pears"))
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "two", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt"}}})
	if q := f.queue(sid); len(q) != 1 || len(q[0].GetAttachments()) != 1 || q[0].GetAttachments()[0].GetSize() != 11 {
		t.Fatalf("queue %v", q)
	}
	f.agent.release <- nil
	f.started("two\n\n[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(notes, uploadPrefix), "n.txt") + "]")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFilesThatCannotBeSentAreRefused(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	notes := f.upload([]byte("plant pears"))
	sum := sha256.Sum256([]byte("never written"))
	missing := uploadPrefix + hex.EncodeToString(sum[:])
	many := make([]*apppb.Attachment, maxAttachments+1)
	for i := range many {
		many[i] = &apppb.Attachment{Blob: notes, Name: "n.txt"}
	}
	for name, c := range map[string]struct {
		m    *apppb.SendMessage
		code string
	}{
		"nothing":       {&apppb.SendMessage{SessionId: sid}, "invalid"},
		"too many":      {&apppb.SendMessage{SessionId: sid, Attachments: many}, "invalid"},
		"not a blob":    {&apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: "image/x", Name: "n"}}}, "invalid"},
		"a path":        {&apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: notes, Name: "../n.txt"}}}, "invalid"},
		"no name":       {&apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: notes}}}, "invalid"},
		"dots":          {&apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: notes, Name: ".."}}}, "invalid"},
		"gone":          {&apppb.SendMessage{SessionId: sid, Attachments: []*apppb.Attachment{{Blob: missing, Name: "n.txt"}}}, "not_found"},
		"past the text": {&apppb.SendMessage{SessionId: sid, Text: "ab", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt", At: 3}}}, "invalid"},
		"mid character": {&apppb.SendMessage{SessionId: sid, Text: "é", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt", At: 1}}}, "invalid"},
	} {
		f.reject(c.code, "session.send", c.m)
		if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			t.Fatalf("%s: started", name)
		}
	}
	// A Node without a place for them takes no files.
	plain := newFixture(t)
	create(plain)
	if _, err := plain.app.keepUpload(context.Background(), []byte("x")); !isRejection(err) {
		t.Fatalf("written without a place: %v", err)
	}
	plain.reject("invalid", "session.send", &apppb.SendMessage{SessionId: sid, Text: "x", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt"}}})
}

func TestFileGoneBeforeItsTurnFailsTheTurn(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	notes := f.upload([]byte("plant pears"))
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "two", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt"}}})
	if err := os.Remove(filepath.Join(f.app.Uploads, strings.TrimPrefix(notes, uploadPrefix))); err != nil {
		t.Fatal(err)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); !strings.Contains(got, "TURN_STATUS_FAILED") || !strings.Contains(got, "attach it again") {
		t.Fatalf("last turn %s", got)
	}
}

func TestUploadsKeepTheLatestWithinTheirBound(t *testing.T) {
	u := uploads{dir: t.TempDir(), limit: 5, use: &storeUse{}}
	write := func(s string) string {
		name, err := u.write(context.Background(), []byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(name, uploadPrefix)
	}
	old := write("0123456789")
	used := write("abcdefghij")
	if _, err := u.files("", []*apppb.Attachment{{Blob: uploadPrefix + old, Name: "o.txt"}}); err != nil {
		t.Fatal(err)
	}
	// A day on, no message may still name them.
	past := time.Now().Add(-uploadHold - time.Hour)
	for _, id := range []string{old, used} {
		_ = os.Chtimes(filepath.Join(u.dir, id), past, past)
		_ = os.Chtimes(u.pinPath(id), past, past)
		past = past.Add(time.Minute)
	}
	// Files sent are used, and so kept longer.
	if _, err := u.attach("", []*apppb.Attachment{{Blob: uploadPrefix + used, Name: "u.txt"}}); err != nil {
		t.Fatal(err)
	}
	latest := write("ABCDEFGHIJ")
	for id, want := range map[string]bool{old: false, used: true, latest: true} {
		if _, err := os.Stat(filepath.Join(u.dir, id)); (err == nil) != want {
			t.Errorf("%s kept: %v, want %v", id, err == nil, want)
		}
	}
	if _, err := os.Stat(filepath.Join(u.dir, "named", old)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("names of a file gone are left: %v", err)
	}
}

func isRejection(err error) bool {
	var r *state.Rejection
	return errors.As(err, &r)
}

func TestATurnKeepsWhatStartedIt(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	notes := f.upload([]byte("plant pears"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "look", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt"}}})
	f.started("look\n\n[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(notes, uploadPrefix), "n.txt") + "]")
	// While it runs.
	if r := f.turn(1); r.GetPrompt() != "look" || len(r.GetAttachments()) != 1 || r.GetAttachments()[0].GetName() != "n.txt" {
		t.Fatalf("running turn %v", r)
	}
	// And after the agent failed without recording it.
	f.agent.release <- errors.New("model unavailable")
	f.waitIdle(sid)
	if r := f.turn(1); r.GetPrompt() != "look" || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("failed turn %v", r)
	}
}

func TestPiecesPutGivenFilesWhereTheySit(t *testing.T) {
	shot := File{Name: "shot.png", Path: "/u/shot.png", At: 5}
	first := File{Name: "first.png", Path: "/u/first.png"}
	notes := File{Name: "notes.txt", Path: "/u/notes.txt", At: 2}
	image := func(f File) bool { return strings.HasSuffix(f.Name, ".png") }
	got := Prompt{Text: "look here", Files: []File{shot, notes, first}}.Pieces(image)
	text := func(p Piece) string {
		if p.File != nil {
			return "<" + p.File.Name + ">"
		}
		return p.Text
	}
	var out []string
	for _, p := range got {
		out = append(out, text(p))
	}
	// Those not given are named after the text, as Told names them.
	if want := "<first.png>|look |<shot.png>|here\n\n[Attached: /u/notes.txt]"; strings.Join(out, "|") != want {
		t.Fatalf("pieces %q, want %q", strings.Join(out, "|"), want)
	}
}

// A conversation started with files commits them with it: a refused file,
// even after one that is fine, leaves no session or queued message behind,
// so the same one can be started again, and once only.
func TestFirstMessageFilesCommitWithTheSession(t *testing.T) {
	f := newUploadFixture(t)
	shot, notes := f.upload(pngHead), f.upload([]byte("plant pears"))
	m := &apppb.CreateSessionWithFiles{
		Session: &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Prompt: "read"},
		Attachments: []*apppb.Attachment{
			{Blob: shot, Name: "shot.png"}, {Blob: notes, Name: "../notes.txt"},
		},
	}
	f.reject("invalid", "session.createWithFiles", m)
	if rows := f.rows(sessions); len(rows) != 0 {
		t.Fatalf("a refused first message left sessions %v", rows)
	}
	if q := f.queue(sid); len(q) != 0 {
		t.Fatalf("a refused first message left queued %v", q)
	}
	m.Attachments[1].Name = "notes.txt"
	f.must("session.createWithFiles", m)
	named := func(blob, name string) string {
		return "[Attached: " + filepath.Join(f.app.Uploads, "named", strings.TrimPrefix(blob, uploadPrefix), name) + "]"
	}
	f.started("read\n\n" + named(shot, "shot.png") + "\n" + named(notes, "notes.txt"))
	// Sent again as a new command, it is refused before anything is queued.
	f.reject("exists", "session.createWithFiles", m)
	if q := f.queue(sid); len(q) != 0 {
		t.Fatalf("starting again queued %v", q)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}
