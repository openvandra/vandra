package app

import (
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestQueuedMessageEditsKeepFilesAndPublishOnlyTheEntry(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	notes := f.upload([]byte("plant pears"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "two", Attachments: []*apppb.Attachment{{Blob: notes, Name: "n.txt"}}})
	before := f.queue(sid)[0]
	page, err := f.srv.Read(f.ctx, sessions, 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: before.GetId(), Text: "edited"})
	want := proto.Clone(before).(*apppb.QueuedMessage)
	want.Text = "edited"
	if got := f.queue(sid)[0]; !proto.Equal(got, want) {
		t.Fatalf("queued message %v, want %v", got, want)
	}
	if changes, err := f.srv.Read(f.ctx, sessions, page.Head, 1000, 1<<20); err != nil || len(changes.Rows) != 0 {
		t.Fatalf("session changes %v, %v", changes.Rows, err)
	}
	changes, err := f.srv.Read(f.ctx, queueCollection(sid), page.Head, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	published := &apppb.QueuedMessage{}
	for _, e := range changes.Rows {
		if e.ID == turnID(before.GetId()) {
			if err := proto.Unmarshal(e.Data, published); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !proto.Equal(published, want) {
		t.Fatalf("published entry %v", published)
	}
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: before.GetId()})
	want.Text = ""
	if got := f.queue(sid)[0]; !proto.Equal(got, want) {
		t.Fatalf("files-only message %v, want %v", got, want)
	}
}

func TestQueuedMessageEditsRejectInvalidTextAndOtherSessions(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", send("two"))
	const other = "otheraaaaaaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Cwd: t.TempDir()})
	s := f.session(sid)
	id := f.queue(sid)[0].GetId()
	for name, c := range map[string]struct {
		m    *apppb.EditQueued
		code string
	}{
		"empty":           {&apppb.EditQueued{SessionId: sid, Id: id}, "invalid"},
		"too large":       {&apppb.EditQueued{SessionId: sid, Id: id, Text: strings.Repeat("é", maxPrompt/2+1)}, "invalid"},
		"not queued":      {&apppb.EditQueued{SessionId: sid, Id: id + 1, Text: "x"}, "not_found"},
		"other session":   {&apppb.EditQueued{SessionId: other, Id: id, Text: "x"}, "not_found"},
		"missing session": {&apppb.EditQueued{SessionId: "missing", Id: id, Text: "x"}, "not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			f.reject(c.code, "session.editQueued", c.m)
			if got := f.session(sid); !proto.Equal(got, s) {
				t.Fatalf("session changed after rejection: %v", got)
			}
		})
	}
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: "edited"})
	f.agent.release <- nil
	f.started("edited")
	f.reject("not_found", "session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: "too late"})
}

func TestQueuedMessageEditsRespectTheQueueByteLimit(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", send("x"))
	for range 3 {
		f.must("session.send", send(strings.Repeat("y", maxPrompt)))
	}
	f.must("session.send", send("z"))
	id := f.queue(sid)[0].GetId()
	text := strings.Repeat("é", maxPrompt/2)
	f.reject("busy", "session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: text})
	if got := f.queue(sid)[0].GetText(); got != "x" {
		t.Fatalf("text after rejection %q", got)
	}
	// Replacing the old text counts only the new bytes, including at the limit.
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: strings.Repeat("x", maxPrompt-1)})
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: "short"})
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[4].GetId()})
	f.must("session.editQueued", &apppb.EditQueued{SessionId: sid, Id: id, Text: text})
	if got := f.queue(sid)[0].GetText(); got != text {
		t.Fatal("text at the message and queue byte limits was not saved")
	}
}
