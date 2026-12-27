package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationSettingsChangeQueued(t *testing.T) {
	for _, disable := range []bool{false, true} {
		f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
			if r.Target == "ja" {
				return "続けて", nil
			}
			return "Continue", nil
		})
		f.must("session.send", send("First"))
		f.started("First")
		f.must("session.send", send("继续"))
		queued := f.queue(sid)[0]
		// Simulate a rejected steer returned to the queue with a cached result.
		queued.Translation.Result = "Continue"
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			q, err := loadQueue(tx, sid)
			if err != nil {
				return err
			}
			return q.put(queued)
		}); err != nil {
			t.Fatal(err)
		}
		f.must("session.send", send("继续"))
		m := &apppb.SetTranslation{SessionId: sid, Disable: disable}
		if !disable {
			m.Settings = &apppb.TranslationSettings{Mine: "zh", Ai: "ja", Provider: pid, Model: "small"}
		}
		f.must("session.translation", m)
		for _, e := range f.queue(sid) {
			d := e.GetTranslation()
			if d == nil || d.Result != "" || d.Failed || disable != stoppedDraft(e) || !disable && (d.Settings.Ai != "ja" || d.Attempt == queued.Translation.Attempt) {
				t.Errorf("stale draft after settings change: %v", d)
			}
		}
		f.agent.release <- nil
		if t.Failed() {
			return
		}
		if !disable {
			for range 2 {
				f.started("続けて")
				f.agent.release <- nil
			}
		}
		f.waitIdle(sid)
		if disable && (len(f.queue(sid)) != 2 || !f.queueIndex(sid).Paused) {
			t.Fatal("disabled translation lost queued messages")
		}
	}
}

func TestTranslationSettingsCancelActive(t *testing.T) {
	entered := make(chan struct{})
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		close(entered)
		<-ctx.Done()
		return "", ctx.Err()
	})
	f.must("session.send", send("继续"))
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal("not translating")
	}
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Disable: true})
	if q := f.queueIndex(sid); q.Starting != nil || len(q.Order) != 1 || !stoppedDraft(f.queue(sid)[0]) || f.session(sid).Turns != 0 {
		t.Fatal("disabling left an in-flight draft")
	}
}

func TestTranslationSteerInProgress(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		_, err = q.handOver(&apppb.QueuedMessage{Id: 1, Text: "继续", Translation: &apppb.TranslationDraft{Result: "Continue"}}, "turn", true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	q := f.translationView()
	if len(q.Translations) != 1 || !q.Translations[0].Delivering || q.Translations[0].Uncertain {
		t.Fatal("pending delivery reported as lost acknowledgement")
	}
}

func TestTranslationLiteralSeparation(t *testing.T) {
	for _, tc := range [][2]string{{"把 ./a.go 改成 ./b.go", "Change ⟦0⟧⟦1⟧"}, {"把 ./a.go 改成 ./b.go", "Check⟦0⟧and⟦1⟧"}, {"第一行\n第二行", "First line\n"}, {"第一行\n第二行", "\nSecond line"}, {"打开 ./a.go ./b.go", "Open ⟦0⟧⟦1⟧"}} {
		_, restore := protectText(tc[0], nil)
		if bad, err := restore(tc[1]); err == nil {
			t.Errorf("accepted damaged output %q", bad)
		}
	}
	_, restore := protectText("把 ./a.go 改成 ./b.go", nil)
	if got, err := restore("Change ⟦0⟧ to ⟦1⟧"); err != nil || got != "Change ./a.go to ./b.go" {
		t.Fatal("valid separation rejected", got, err)
	}
}

func TestTranslationLongStreamWork(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "完成", nil })
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	// Hold the consumer and count how many snapshots would be parsed.
	r.running = true
	scheduled := 0
	s := "Intro\n\n```go\n"
	for range 300 {
		s += "println()\n"
		r.offer(&apppb.Item{Id: "long", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: s}}}, false)
		if r.pending != nil {
			scheduled++
			r.pending = nil
		}
	}
	if scheduled > 15 {
		t.Errorf("scheduled %d parses inside a single code block", scheduled)
	}
	s = strings.Repeat("Hello\n\n", 65)
	r.process(replyText{item: "limit", text: s})
	if !f.translationView().Translations[0].Failed {
		t.Fatal("missing fallback at block limit")
	}
	before, err := f.srv.Read(f.ctx, queueCollection(sid), 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		s += "more\n\n"
		r.process(replyText{item: "limit", text: s})
	}
	after, err := f.srv.Read(f.ctx, queueCollection(sid), 0, 1000, 1<<20)
	if err != nil || before.Head != after.Head {
		t.Errorf("rewrote capped copy: %d -> %d, %v", before.Head, after.Head, err)
	}
}
