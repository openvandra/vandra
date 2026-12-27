package app

import (
	"encoding/json"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTranslationSeparateDeviceCollections(t *testing.T) {
	devices := newFakeDevices()
	key := keywire.Key{}
	devices.stand(key.String(), "member")
	f := newFixtureWith(t, func(gate *gate) Agent { return gate }, func(app *App) { app.Devices = devices })
	create(f)
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.send", send("queued"))
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		queue, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		copy := &apppb.TranslationCopy{Turn: turnID(1), Item: "reply", Source: "Open", Text: "打开"}
		if err := queue.keepTranslation(copy); err != nil {
			return err
		}
		copy.Source += " file"
		copy.Text += "文件"
		return queue.writeCopy(copyKey(copy), copy, len("Open"), len("打开"))
	}); err != nil {
		t.Fatal(err)
	}
	for id, data := range f.rows(queueCollection(sid)) {
		if id == queueIndex {
			continue
		}
		var entry apppb.QueuedMessage
		if proto.Unmarshal(data, &entry) != nil || entry.Text != "queued" {
			t.Fatal("a legacy queue reader received a display row")
		}
	}
	for collection, count := range map[string]int{queueCollection(sid): 2, translationsOf(sid): 3} {
		data, err := f.app.CallAsDevice(f.ctx, key, collection, []byte("{}"))
		var page localRows
		if err != nil || json.Unmarshal(data, &page) != nil || len(page.Rows) != count {
			t.Fatalf("device read returned %d rows, want %d: %v", len(page.Rows), count, err)
		}
	}
}

func TestTranslationDeletedSessionCleanup(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.stop()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, id := range []string{sid, "gone", "pending-only"} {
			q, err := loadQueue(tx, id)
			if err != nil {
				return err
			}
			if id == "pending-only" {
				return q.setPending(1, &apppb.TranslationCopy{Entry: 1, Outgoing: true, Text: "保留", Uncertain: true})
			}
			if err := q.keepTranslation(&apppb.TranslationCopy{Item: "reply", Source: "Read", Text: "读"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.indexSessions(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(translationsOf(sid))) == 0 || len(f.rows(translationUsage)) != 1 || len(f.rows(translationsOf("gone"))) != 0 || len(f.rows(translationsOf("pending-only"))) != 0 {
		t.Fatal("startup did not retain exactly the live session's translations")
	}
}

func TestTranslationRebuildUsageAcrossBlocks(t *testing.T) {
	f := newFixture(t)
	create(f)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		queue, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		copy := &apppb.TranslationCopy{Turn: turnID(1), Item: "reply", Source: "a", Text: "甲"}
		if err := queue.keepTranslation(copy); err != nil {
			return err
		}
		copy.Source, copy.Text = "ab", "甲乙"
		if err := queue.writeCopy(copyKey(copy), copy, 1, len("甲")); err != nil {
			return err
		}
		if err := tx.Delete(translationUsage, sid); err != nil {
			return err
		}
		return queue.keepTranslation(copy)
	}); err != nil {
		t.Fatal(err)
	}
	var usage apppb.TranslationUsage
	if err := proto.Unmarshal(f.rows(translationUsage)[sid], &usage); err != nil || usage.Rows != 1 || usage.Bytes == 0 || usage.Bytes > 384<<10 {
		t.Fatal("replacement did not account for all removed blocks")
	}
}

func TestTranslationOutstandingDeliverySurvivesEviction(t *testing.T) {
	f := newFixture(t)
	create(f)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		queue, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		entry := &apppb.QueuedMessage{Id: 1, Text: "保留", Translation: &apppb.TranslationDraft{Result: "Keep"}}
		if err := queue.handOver(entry, turnID(1), true); err != nil {
			return err
		}
		if err := queue.settleTranslation(entry.Id, apppb.SentMessage_STATE_UNCONFIRMED); err != nil {
			return err
		}
		for index := range 100 {
			if err := queue.keepTranslation(&apppb.TranslationCopy{Outgoing: true, Entry: int64(index + 2), Text: strings.Repeat("x", 4096)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	copies := f.translationView().Translations
	if last := copies[len(copies)-1]; !last.Uncertain || last.Text != "保留" || last.Source != "Keep" {
		t.Fatal("eviction lost an outstanding delivery")
	}
	dismiss := &apppb.ResolveTranslation{SessionId: sid, Id: 1, Dismiss: true}
	f.must("queue.translate", dismiss)
	f.reject("conflict", "queue.translate", dismiss)
	if len(f.translationView().Translations) != len(copies)-1 {
		t.Fatal("dismissal did not clear exactly one outstanding delivery")
	}
}
