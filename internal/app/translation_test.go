package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func translating(t *testing.T, process TextProcessor) *fixture {
	dir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = dir; a.ProcessText = process })
	enableTestTranslation(f)
	return f
}

func enableTestTranslation(f *fixture) {
	create(f)
	p := keyless()
	p.Dialects = []string{"openai.chat_completions"}
	f.must("provider.save", p)
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Provider: pid, Model: "small"}})
}

type translationView struct {
	*apppb.QueueIndex
	Translations []*apppb.TranslationCopy
}

func (f *fixture) translationView() *translationView {
	f.t.Helper()
	view := new(translationView)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		view.QueueIndex = q.index
		view.Translations, err = q.displayCopies("")
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return view
}

func awaitTranslation(t *testing.T, f *fixture, ready func(*translationView) bool) *translationView {
	t.Helper()
	for {
		q := f.translationView()
		if ready(q) {
			return q
		}
		if f.ctx.Err() != nil {
			t.Fatalf("translation did not settle: %v", q)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTranslationFailureRetainsAndResolvesOnce(t *testing.T) {
	for _, original := range []bool{false, true} {
		var calls atomic.Int32
		f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
			if calls.Add(1) == 1 {
				return "", context.DeadlineExceeded
			}
			return "Hello", nil
		})
		f.must("session.send", send("你好"))
		q := awaitTranslation(t, f, func(q *translationView) bool { return q.GetStarting().GetTranslation().GetFailed() })
		if q.Starting.Text != "你好" || f.session(sid).Turns != 0 {
			t.Fatal("lost or delivered original")
		}
		resolve := &apppb.ResolveTranslation{SessionId: sid, Id: q.Starting.Id, Attempt: q.Starting.Translation.Attempt, Original: original}
		f.must("queue.translate", resolve)
		f.reject("conflict", "queue.translate", resolve)
		if original {
			f.started("你好")
		} else {
			f.started("Hello")
		}
		f.agent.release <- nil
		f.waitIdle(sid)
		if f.session(sid).Turns != 1 {
			t.Fatal("replayed")
		}
	}
}

func TestTranslationAtHandoff(t *testing.T) {
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		if r.Direction == "in" && r.Source == "en" && r.Target == "zh" {
			return "嗨", nil
		}
		switch r.Text {
		case "新的":
			return "New", nil
		case "继续":
			return "Continue", nil
		}
		return "", errors.New("unexpected input")
	})
	f.must("session.send", send("Already English"))
	f.started("Already English")
	f.must("session.send", send("旧的"))
	f.must("queue.edit", &apppb.EditQueued{SessionId: sid, Id: f.queue(sid)[0].Id, Text: "新的"})
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "继续", Steer: true})
	f.steered("Continue")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
	f.started("New")
	f.agent.release <- nil
	f.waitIdle(sid)
	awaitTranslation(t, f, func(q *translationView) bool {
		for _, v := range q.Translations {
			if v.Text == "嗨" && v.Source == "hi" {
				return true
			}
		}
		return false
	})
}

func TestTranslationProtectsLiteralsAndRejectsNewActions(t *testing.T) {
	input := "检查 @sam `x` ./a.go fooBar foo_id 125 https://example.org/a\n\n~~~sh\ncmd\n\nexit\n~~~\n\ngit status"
	masked, restore := protectText(input, nil)
	if strings.Contains(masked, "cmd") || strings.Contains(masked, "sam") || !strings.Contains(masked, "git status") || !strings.Contains(masked, "125") || strings.Contains(masked, "foo") {
		t.Fatal(masked)
	}
	got, err := restore(strings.ReplaceAll(masked, "检查", "Check"))
	if err != nil || got != strings.ReplaceAll(input, "检查", "Check") {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"/compact", "", masked + masked, masked + " ⟦99⟧"} {
		if _, err := restore(bad); err == nil {
			t.Fatal("accepted altered literals or action")
		}
	}
}

func TestTranslationStreamingDoesNotRepeatAndSurvivesRestart(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		calls.Add(1)
		if r.Text == "First" {
			return "第一段", nil
		}
		return "", errTranslation
	})
	s := f.queueIndex(sid).Translation
	r := newReplies(f.app, f.ctx, sid, turnID(1), s)
	emit := func(body string, final bool) {
		r.offer(&apppb.Item{Id: "reply", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: body}}}, final)
	}
	r.offer(&apppb.Item{Id: "tool", Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{}}}, true)
	emit("First\n\nSec", false)
	awaitTranslation(t, f, func(q *translationView) bool {
		return len(q.Translations) == 1 && q.Translations[0].Text == "第一段\n\n"
	})
	emit("First\n\nSecon", false)
	emit("First\n\nSecond", true)
	awaitTranslation(t, f, func(q *translationView) bool { return q.Translations[0].Failed })
	f.stop()
	f.restart()
	q := f.translationView()
	if q.Translation.Mine != "zh" || q.Translations[0].Text != "第一段\n\nSecond" || calls.Load() != 2 {
		t.Fatal("display cache lost or translated twice")
	}
}

func TestTranslationCancelNeverReleasesPrompt(t *testing.T) {
	start, stop := make(chan struct{}), make(chan struct{})
	f := translating(t, func(ctx context.Context, _ *apppb.TextRequest) (string, error) {
		close(start)
		<-ctx.Done()
		close(stop)
		return "Late", nil
	})
	f.must("session.send", send("取消"))
	select {
	case <-start:
	case <-f.ctx.Done():
		t.Fatal("processor not reached")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	select {
	case <-stop:
	case <-f.ctx.Done():
		t.Fatal("processor not canceled")
	}
	f.waitIdle(sid)
	if f.session(sid).Turns != 0 || f.starting(sid) != nil {
		t.Fatal("canceled draft was sent")
	}
}

func TestTranslationEvictsOldestAndMovesFiles(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		for i := range 120 {
			if err := q.keepTranslation(&apppb.TranslationCopy{Entry: int64(i), Outgoing: true, Text: strings.Repeat("a", 4096)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v := f.translationView().Translations
	if len(v) >= 100 || v[0].Entry == 0 || v[len(v)-1].Entry != 119 {
		t.Fatal("display cache did not roll")
	}
	files := []*apppb.Attachment{{Name: "notes.md", At: 6}}
	masked, restore := protectText("打开notes.md", files)
	result, err := restore(strings.Replace(masked, "打开", "Open ", 1))
	if err != nil || result != "Open notes.md" || files[0].At != 5 {
		t.Fatal(result, files, err)
	}
}

func TestTranslationCannotDispatchModelCommands(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "/compact", nil })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, commands, sid, &apppb.SessionCommands{Commands: []*apppb.Command{{Name: "compact"}}})
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("你好"))
	awaitTranslation(t, f, func(q *translationView) bool { return q.GetStarting().GetTranslation().GetFailed() })
	if f.session(sid).Turns != 0 {
		t.Fatal("command delivered")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("session.send", send("/help"))
	f.started("/help")
	f.agent.release <- nil
}

func TestTranslationSettingsAndEndpointChange(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { calls.Add(1); return "Hello", nil })
	bad := &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh\n", Ai: "en", Provider: pid, Model: "small"}}
	f.reject("invalid", "session.translation", bad)
	before := f.queueIndex(sid).Translation
	p := keyless()
	p.Dialects = []string{translationDialect}
	p.Name = "Updated"
	f.must("provider.save", p)
	f.reject("invalid", "session.translation", &apppb.SetTranslation{SessionId: sid, Settings: before})
	f.must("session.send", send("你好"))
	awaitTranslation(t, f, func(q *translationView) bool { return q.GetStarting().GetTranslation().GetFailed() })
	if calls.Load() != 0 {
		t.Fatal("sent to a changed provider")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Disable: true})
	f.must("session.send", send("你好"))
	f.started("你好")
	f.agent.release <- nil
	f.waitIdle(sid)
	if calls.Load() != 0 || f.queueIndex(sid).Translation != nil {
		t.Fatal("translation still enabled")
	}
}

func TestTranslationToolNamesAreProse(t *testing.T) {
	for _, source := range []string{"git commit failed", "docker 容器启动不了", "先运行 npm run build，再看 git status。", "Try a python script.", "echo hello", "Check 3 files in 10s."} {
		if masked, _ := protectText(source, nil); masked != source {
			t.Errorf("masked ordinary words: %q", masked)
		}
		if masked, _ := protectMarkdown(source); masked != source {
			t.Errorf("masked ordinary reply: %q", masked)
		}
	}
	if needsTranslation("This is ready.", "zh-Hans", "en") || needsTranslation("准备好了。", "en", "zh") {
		t.Fatal("already in target language")
	}
}

func TestTranslationResumesOnlyUnfinishedReplyAfterRestart(t *testing.T) {
	started := make(chan struct{})
	f := translating(t, func(ctx context.Context, req *apppb.TextRequest) (string, error) {
		if req.Direction == "out" {
			return "Hi", nil
		}
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})
	f.must("session.send", send("你好"))
	f.started("Hi")
	f.agent.release <- nil
	f.waitIdle(sid)
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal("missing final paragraph")
	}
	f.stop()
	f.app = New(f.offered)
	f.app.Secrets = t.TempDir()
	var calls atomic.Int32
	f.app.ProcessText = func(_ context.Context, req *apppb.TextRequest) (string, error) {
		calls.Add(1)
		if req.Direction != "in" || req.Text != "hi" {
			return "", errTranslation
		}
		return "你好", nil
	}
	f.srv = openState(f.app, f.store)
	f.start()
	awaitTranslation(t, f, func(q *translationView) bool {
		for _, c := range q.Translations {
			if !c.Outgoing && c.Text == "你好" {
				return true
			}
		}
		return false
	})
	if f.session(sid).Turns != 1 || calls.Load() != 1 {
		t.Fatal("replayed a turn or a translation")
	}
}

type uncertainTranslationGate struct{ *gate }

func (g uncertainTranslationGate) Steer(_ context.Context, _ SessionRef, p Prompt) error {
	g.steered <- p.Text
	return errors.New("acknowledgement lost")
}

func TestTranslationUnconfirmedSteerNeverRequeues(t *testing.T) {
	dir := t.TempDir()
	f := newFixtureWith(t, func(g *gate) Agent { return uncertainTranslationGate{g} }, func(a *App) {
		a.Secrets = dir
		a.ProcessText = func(context.Context, *apppb.TextRequest) (string, error) { return "Continue", nil }
	})
	enableTestTranslation(f)
	f.must("session.send", send("First"))
	f.started("First")
	f.must("session.send", send("Later"))
	m := &apppb.SendMessage{SessionId: sid, Text: "继续", Steer: true, SentId: sentNext}
	f.must("session.send", m)
	f.steered("Continue")
	f.waitIdle(sid)
	f.stop()
	f.restart()
	f.must("session.send", m)
	q := f.translationView()
	if len(q.Translations) != 1 || !q.Translations[0].Uncertain || q.Translations[0].Text != "继续" || q.Starting != nil || queueOf(f.queue(sid)) != "Later" || len(q.Steering) != 0 || !q.Paused || f.turnRecord(sid).UnconfirmedSteer == 0 {
		t.Fatal("lost uncertainty or automatically retried")
	}
}

func TestTranslationOriginalSteerLostReceipt(t *testing.T) {
	for _, choice := range []string{"held", "failed"} {
		t.Run(choice, func(t *testing.T) {
			f := newFixtureWith(t, func(g *gate) Agent { return uncertainTranslationGate{g} }, func(a *App) {
				a.Secrets = t.TempDir()
				a.ProcessText = func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation }
			})
			enableTestTranslation(f)
			f.must("session.send", send("First"))
			f.started("First")
			m := send("保留原稿")
			m.Steer = choice == "failed"
			f.must("session.send", m)
			var entry *apppb.QueuedMessage
			if m.Steer {
				q := awaitTranslation(t, f, func(q *translationView) bool {
					return len(q.Steering) == 1 && q.Steering[0].GetTranslation().GetFailed()
				})
				entry = q.Steering[0]
				f.must("queue.translate", &apppb.ResolveTranslation{SessionId: sid, Id: entry.Id, Attempt: entry.Translation.Attempt, Original: true})
			} else {
				f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "en-US", Ai: "en", Provider: pid, Model: "small"}})
				entry = f.queue(sid)[0]
				f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: entry.Id, Run: true, OriginalAttempt: entry.Translation.Attempt})
			}
			f.steered(m.Text)
			f.waitIdle(sid)
			f.stop()
			f.restart()
			copies := f.translationView().Translations
			if len(copies) != 1 || !copies[0].Uncertain || copies[0].Text != m.Text || copies[0].Entry != entry.Id || len(f.queue(sid)) != 0 {
				t.Fatal("lost or replayed an unconfirmed original")
			}
			f.must("queue.translate", &apppb.ResolveTranslation{SessionId: sid, Id: entry.Id, Dismiss: true})
			if len(f.translationView().Translations) != 0 {
				t.Fatal("the original could not be dismissed")
			}
		})
	}
}

func TestTranslationSteerWakesWhenReceiptFreesSlot(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return acknowledgedSteer{g} }, func(a *App) {
		a.queueLimit = queueRoom{entries: 1, bytes: minQueueBytes}
		a.Secrets = t.TempDir()
		a.ProcessText = func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation }
	})
	enableTestTranslation(f)
	f.must("session.send", send("Working"))
	f.started("Working")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "First", Steer: true})
	f.steered("First")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "Second", Steer: true})
	awaitTranslation(t, f, func(q *translationView) bool {
		return len(q.Steering) == 1 && q.Steering[0].GetTranslation().GetResult() == "Second"
	})
	// Force the capacity check before releasing the only receipt slot.
	if err := f.app.step(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	f.app.mu.Lock()
	active := f.app.active[sid]
	waiting, acknowledge := active.steeringPending, active.steeringCancel
	f.app.mu.Unlock()
	acknowledge()
	if !waiting {
		t.Fatal("the second steer missed the pending acknowledgement")
	}
	f.steered("Second")
	f.agent.release <- nil
	f.waitIdle(sid)
}
