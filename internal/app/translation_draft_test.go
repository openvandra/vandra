package app

import (
	"context"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTranslationStopOrRefusalKeepsUnsent(t *testing.T) {
	for _, action := range []string{"stop", "refusal"} {
		t.Run(action, func(t *testing.T) {
			f, _ := stopFixture(t)
			create(f)
			f.stop()
			settings := &apppb.TranslationSettings{Mine: "zh", Ai: "en"}
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				return putMessage(tx, queueCollection(sid), queueIndex, &apppb.QueueIndex{Translation: settings})
			}); err != nil {
				t.Fatal(err)
			}
			f.app.Uploads = t.TempDir()
			message := send("原稿")
			file := &apppb.Attachment{Blob: f.upload([]byte("notes")), Name: "notes.txt", At: 3}
			message.Attachments = []*apppb.Attachment{file}
			f.must("session.send", message)
			f.must("session.send", &apppb.SendMessage{SessionId: sid, Steer: true, Text: "追加"})
			first := f.starting(sid)
			if action == "stop" {
				f.must("process.stop", &apppb.StopSession{SessionId: sid})
			} else {
				session := f.session(sid)
				if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
					return f.app.failStarting(tx, session, first, "refused")
				}); err != nil {
					t.Fatal(err)
				}
			}
			entries, index := f.queue(sid), f.queueIndex(sid)
			if queueOf(entries) != "原稿,追加" || !index.Paused || index.Starting != nil || len(index.Steering) != 0 || f.session(sid).Turns != 0 {
				t.Fatal("unsent text was lost, reordered or recorded as a turn")
			}
			if !stoppedDraft(entries[0]) || !stoppedDraft(entries[1]) || entries[0].Translation.Attempt == first.Translation.Attempt {
				t.Fatal("an old attempt can still release the draft")
			}
			if files := entries[0].Attachments; len(files) != 1 || files[0].Blob != file.Blob || files[0].At != file.At {
				t.Fatal("lost the original attachment or its position")
			}
		})
	}
}

func TestTranslationCancelStartsUrgentCompact(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	setCompactSession(f, func(session *apppb.Session) { session.CompactPriority = "on" })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, queueCollection(sid), queueIndex, &apppb.QueueIndex{
			Translation: &apppb.TranslationSettings{Mine: "zh", Ai: "en"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("保留"))
	f.must("session.compact", urgentCompact())
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	start := f.starting(sid)
	if start.GetCommand().GetCompact() == nil || start.StartReason != apppb.StartReason_START_REASON_CANCEL_COMPACT || !start.KeepQueuePaused {
		t.Fatal("urgent compaction did not inherit the cancellation pause")
	}
	if entries := f.queue(sid); queueOf(entries) != "保留" || !stoppedDraft(entries[0]) {
		t.Fatal("compaction released the draft")
	}
}

func TestTranslationEditedCarriedDraft(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.send", send("旧稿"))
	entry := f.queue(sid)[0]
	entry.Messages = []string{"ask"}
	entry.Translation.Result = "Old"
	entry.Translation.Positions = []uint32{2}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, queueCollection(sid), turnID(entry.Id), entry)
	}); err != nil {
		t.Fatal(err)
	}
	edit := &apppb.EditQueued{SessionId: sid, Id: entry.Id, Text: "新稿", Attempt: entry.Translation.Attempt}
	f.must("queue.edit", edit)
	updated := f.queue(sid)[0]
	if !stoppedDraft(updated) || !f.queueIndex(sid).Paused || updated.Translation.Result != "" || len(updated.Translation.Positions) != 0 || updated.Translation.Attempt == edit.Attempt || len(updated.Messages) != 1 {
		t.Fatal("edit retained the old translation or dropped the carried ask")
	}
}

func TestTranslationSameLanguageRequiresConsent(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	f.stop()
	f.must("session.send", send("原稿"))
	f.must("session.send", send("排队"))
	initial := f.queue(sid)[0]
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "en-US", Ai: "en", Provider: pid, Model: "small"}})
	entries := f.queue(sid)
	if queueOf(entries) != "原稿,排队" || !stoppedDraft(entries[0]) || !stoppedDraft(entries[1]) || !f.queueIndex(sid).Paused {
		t.Fatal("same-language settings released a cross-language draft")
	}
	run := &apppb.Unqueue{SessionId: sid, Id: initial.Id, Run: true}
	f.reject("invalid", "queue.remove", run)
	run.OriginalAttempt = initial.Translation.Attempt
	f.reject("conflict", "queue.remove", run)
	run.OriginalAttempt = entries[1].Translation.Attempt
	f.must("queue.remove", run)
	if start := f.starting(sid); start.GetText() != "排队" || stoppedDraft(start) || start.GetTranslation().GetResult() != start.Text {
		t.Fatal("the selected original was not released")
	}
}

func TestTranslationMissingTurnStart(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) {
		t.Error("read a reply from before the turn")
		return "", errTranslation
	})
	f.stop()
	settings := f.queueIndex(sid).Translation
	record := &apppb.Turn{Id: turnID(1), End: proto.Uint64(8)}
	replies := newReplies(f.app, f.ctx, sid, record.Id, settings)
	replies.running = true
	replies.recorded(record, nil, record.GetEnd(), true)
	if replies.recordedRange != nil || replies.sealed {
		t.Fatal("accepted an unstarted range")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := saveTurn(tx, sid, record); err != nil {
			return err
		}
		return replies.remember(tx, record)
	}); err != nil || len(f.rows(pendingReplies)) != 0 {
		t.Fatalf("saved recovery marker for an unstarted turn: %v", err)
	}
	record.StartedMs = 1
	replies.recorded(record, nil, record.GetEnd(), true)
	if replies.recordedRange == nil {
		t.Fatal("rejected a valid first turn at offset zero")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return replies.remember(tx, record) }); err != nil {
		t.Fatal(err)
	}
	f.app.recoverReplies(f.ctx)
	if len(f.rows(pendingReplies)) != 0 {
		t.Fatal("recovery kept a marker for a turn without a start")
	}
}
