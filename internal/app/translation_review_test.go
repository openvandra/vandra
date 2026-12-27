package app

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationReviewOperators(t *testing.T) {
	for _, s := range []string{"Change A -> B", "Compare x > y", "Compare x < y", "Change x => y", "Compare x < y and a > b"} {
		for _, markdown := range []bool{false, true} {
			masked, restore := protectText(s, nil)
			if markdown {
				masked, restore = protectMarkdown(s)
			}
			tr := strings.NewReplacer("Change", "改为", "Compare", "比较", "and", "和")
			got, err := restore(tr.Replace(masked))
			if err != nil || got != tr.Replace(s) {
				t.Errorf("operators in %q: %q, %v", s, got, err)
			}
		}
	}
	_, restore := protectText("I can", nil)
	for _, v := range []string{"می\u200cتوانم", "Working 👩\u200d💻"} {
		if got, err := restore(v); err != nil || got != v {
			t.Errorf("legitimate joiner rejected: %v", err)
		}
	}
}

func TestTranslationReviewSpelledNumbers(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		if calls.Add(1) == 1 {
			return "Open 3 files", nil
		}
		return "Open three files", nil
	})
	got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", "打开三个文件", nil)
	if err != nil || got != "Open 3 files" || calls.Load() != 1 {
		t.Fatalf("number spelling did not recover: %q %v", got, err)
	}
}

func TestTranslationReviewCapacityWaits(t *testing.T) {
	startsProcesses(t)
	starts := make(chan struct{}, 17)
	fast := make(chan struct{}, 1)
	release := make(chan struct{}, 1)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.SessionLimits.MaxActive = 24
		a.Secrets = t.TempDir()
		a.ProcessText = func(ctx context.Context, req *apppb.TextRequest) (string, error) {
			if req.Model == "other" {
				fast <- struct{}{}
				return "", errTranslation
			}
			starts <- struct{}{}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
				return "", errTranslation
			}
		}
	})
	p := keyless()
	p.Dialects = []string{translationDialect}
	f.must("provider.save", p)
	ids := []string{}
	for i := range 17 {
		id := string(rune('a'+i)) + sid[1:]
		ids = append(ids, id)
		f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: id, Cwd: t.TempDir()})
		f.must("session.translation", &apppb.SetTranslation{SessionId: id, Settings: &apppb.TranslationSettings{Mine: "zh", Model: "small", Provider: pid}})
		f.must("session.send", &apppb.SendMessage{SessionId: id, Text: "翻译"})
		if i < 16 {
			select {
			case <-starts:
			case <-f.ctx.Done():
				t.Fatal("missing active translation")
			}
		}
	}
	select {
	case <-starts:
		t.Fatal("exceeded concurrency limit")
	case <-time.After(50 * time.Millisecond):
	}
	// Even a full endpoint with a waiter must leave a different one usable.
	second := keyless()
	second.Name = "Other"
	second.Id = "v" + pid[1:]
	second.Dialects = []string{translationDialect}
	second.Target = manualTarget("http://127.0.0.1:3417", apppb.BaseMode_BASE_MODE_ROOT)
	f.must("provider.save", second)
	create(f)
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Model: "other", Provider: second.Id}})
	f.must("session.send", send("检查"))
	select {
	case <-fast:
	case <-time.After(2 * time.Second):
		t.Error("full endpoint blocked a different provider")
	}
	last := ids[16]
	if d := f.queueIndex(last).GetStarting().GetTranslation(); d == nil || d.Failed {
		t.Fatal("capacity rejected a pending translation")
	}
	release <- struct{}{}
	select {
	case <-starts:
	case <-f.ctx.Done():
		t.Fatal("no translation after capacity became available")
	}
}

func TestTranslationReviewStopRestoresDraft(t *testing.T) {
	for _, failed := range []bool{true, false} {
		started := make(chan struct{}, 1)
		f := translating(t, func(ctx context.Context, req *apppb.TextRequest) (string, error) {
			started <- struct{}{}
			if failed {
				return "", errTranslation
			}
			<-ctx.Done()
			return "Late", nil
		})
		f.app.Uploads = t.TempDir()
		m := send("修改我")
		m.SentId = sentNext
		blob := f.upload([]byte("notes"))
		m.Attachments = []*apppb.Attachment{{Blob: blob, Name: "notes.txt", At: 3}}
		f.must("session.send", m)
		select {
		case <-started:
		case <-f.ctx.Done():
			t.Fatal("not translating")
		}
		q := awaitTranslation(t, f, func(q *translationView) bool { return q.Starting.GetTranslation().GetFailed() == failed })
		old := q.Starting
		f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
		f.waitIdle(sid)
		f.must("session.send", m)
		held := f.queue(sid)
		if len(held) != 1 || !f.queueIndex(sid).Paused || held[0].Id != old.Id || held[0].Text != m.Text || held[0].SentId != m.SentId || len(held[0].Attachments) != 1 || held[0].Attachments[0].Blob != blob || held[0].Attachments[0].At != 3 {
			t.Fatal("stopped draft or its file was lost")
		}
		f.reject("conflict", "queue.translate", &apppb.ResolveTranslation{SessionId: sid, Id: old.Id, Attempt: old.Translation.Attempt, Original: true})
		f.must("queue.edit", &apppb.EditQueued{SessionId: sid, Id: old.Id, Text: "Updated"})
		f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: old.Id})
		if len(f.queue(sid)) != 0 || f.session(sid).Turns != 0 {
			t.Fatal("cancelled prompt dispatched")
		}
	}
}

func TestTranslationReviewLandedBeforeTurnEnd(t *testing.T) {
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) { return "你好", nil })
	f.agent.land = true
	f.must("session.send", send("Read"))
	f.started("Read")
	defer func() { f.agent.release <- nil }()
	awaitTranslation(t, f, func(q *translationView) bool {
		for _, c := range q.Translations {
			if c.Item == "r1" && c.Source == "hi" && c.Text == "你好" {
				return true
			}
		}
		return false
	})
}

func TestTranslationReviewLongTurn(t *testing.T) {
	release := make(chan struct{})
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "收到", nil
		}
	})
	f.must("session.send", send("Read"))
	f.started("Read")
	for i := range 48 {
		if err := f.agent.write(SessionRef{ID: sid}, "agent", fmt.Sprintf("item%d", i), fmt.Sprintf("Statement %c", 'A'+i%26)); err != nil {
			t.Fatal(err)
		}
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	close(release)
	awaitTranslation(t, f, func(q *translationView) bool {
		for _, v := range q.Translations {
			if v.Item == "r1" {
				return true
			}
		}
		return false
	})
	if n := len(f.translationView().Translations); n != 49 {
		t.Fatalf("translated %d of 49 recorded replies", n)
	}
}

func TestTranslationReviewWokenTurn(t *testing.T) {
	w := &wakes{}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w }, func(a *App) {
		a.Secrets = t.TempDir()
		a.ProcessText = func(_ context.Context, r *apppb.TextRequest) (string, error) { return "新消息", nil }
	})
	create(f)
	p := keyless()
	p.Dialects = []string{translationDialect}
	f.must("provider.save", p)
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Model: "small", Provider: pid}})
	f.must("session.send", send("Read"))
	f.started("Read")
	f.agent.release <- nil
	f.waitIdle(sid)
	w.wake()
	f.started("woken")
	f.agent.release <- nil
	f.waitIdle(sid)
	awaitTranslation(t, f, func(q *translationView) bool {
		for _, v := range q.Translations {
			if v.Item == "w1" && v.Turn == turnID(2) && v.Text == "新消息" {
				return true
			}
		}
		return false
	})
}

func TestTranslationReviewRejectPartialAndRepeatedDigits(t *testing.T) {
	for _, tc := range [][2]string{{"打开文件然后检查", "Open files然后检查"}, {"打开 3 个文件，然后再检查 3 个文件", "Open 3 files"}} {
		var calls atomic.Int32
		f := translating(t, func(_ context.Context, req *apppb.TextRequest) (string, error) { calls.Add(1); return tc[1], nil })
		if _, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", tc[0], nil); err == nil || calls.Load() > 2 {
			t.Fatal("accepted partial translation or retried without a bound")
		}
	}
}

func TestTranslationReviewStopStaysParked(t *testing.T) {
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		if r.Text == "修改" {
			return "Edited", nil
		}
		return "", errTranslation
	})
	f.must("session.send", send("未发送"))
	awaitTranslation(t, f, func(q *translationView) bool { return q.Starting.GetTranslation().GetFailed() })
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	q := f.queue(sid)
	if len(q) != 1 {
		t.Fatal("nothing to edit")
	}
	f.must("queue.edit", &apppb.EditQueued{SessionId: sid, Id: q[0].Id, Text: "修改"})
	f.must("session.send", send("Other"))
	f.started("Other")
	f.agent.release <- nil
	f.waitIdle(sid)
	if len(f.queue(sid)) != 1 || !f.queueIndex(sid).Paused || f.session(sid).Turns != 1 {
		t.Fatal("a later turn released the stopped draft")
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q[0].Id, Run: true})
	f.started("Edited")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).Turns != 2 || len(f.queue(sid)) != 0 {
		t.Fatal("manual dispatch did not consume the draft exactly once")
	}
}
