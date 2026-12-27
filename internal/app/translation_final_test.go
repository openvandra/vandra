package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationScaleWordsAndTwice(t *testing.T) {
	for _, unit := range []string{"million", "thousand", "billion", "hundred", "Million"} {
		if !sameNumbers("Processed 2 "+unit+" rows.", "处理了大量数据。") || sameNumbers("Processed 2 "+unit+" rows in 5 batches.", "处理了大量数据。") {
			t.Errorf("wrong exemption for %q", unit)
		}
	}
	if sameNumbers("Wait 2 milliseconds", "Wait a moment.") || sameNumbers("Check 2 millionaires", "Check the list.") || sameNumbers("重试 2 次，等 2 秒", "Retry twice.") {
		t.Error("exempted an unrelated or repeated count")
	}
}

func TestTranslationSameLanguageFence(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	const text = "日志如下：\n```\n出了什么问题？"
	for _, lang := range []string{"zh", "zh-Hans"} {
		s := &apppb.TranslationSettings{Mine: lang, Ai: "zh"}
		got, err := f.app.translate(f.ctx, sid, s, "out", text, nil)
		if err != nil || got != text {
			t.Errorf("blocked same-language text %s: %v", lang, err)
		}
	}
}

func TestTranslationUnclosedFenceReason(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { calls.Add(1); return "", errTranslation })
	f.must("session.send", send("检查一下：\n```\n怎么修"))
	q := awaitTranslation(t, f, func(q *translationView) bool { return q.Starting.GetTranslation().GetFailed() })
	if !q.Starting.Translation.UnclosedFence || calls.Load() != 0 || f.session(sid).Turns != 0 {
		t.Fatal("unsent draft did not retain its unclosed fence reason before contacting the processor")
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q.Starting.Id})
	f.must("session.send", send("再试一次"))
	q = awaitTranslation(t, f, func(q *translationView) bool { return q.Starting.GetTranslation().GetFailed() })
	if q.Starting.Translation.UnclosedFence || calls.Load() != 1 {
		t.Error("provider failure was mistaken for an unfinished code block")
	}
}

func TestTranslationMessagePrefix(t *testing.T) {
	var calls atomic.Int32
	var correct atomic.Bool
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		if calls.Add(1) == 2 && correct.Load() {
			if !strings.Contains(r.Feedback, "vandra-message") {
				return "", errTranslation
			}
			return "Please check the logs.", nil
		}
		return "  <vandra-message from=\"example\">Check the logs.</vandra-message>", nil
	})
	s := f.queueIndex(sid).Translation
	if got, err := f.app.translate(f.ctx, sid, s, "out", "请检查日志", nil); err == nil || calls.Load() != 2 {
		t.Errorf("accepted a message envelope or missed retry: %q, attempts=%d", got, calls.Load())
	}
	calls.Store(0)
	correct.Store(true)
	if got, err := f.app.translate(f.ctx, sid, s, "out", "请检查日志", nil); err != nil || got != "Please check the logs." || calls.Load() != 2 {
		t.Error("message envelope did not get a specific correction")
	}
}

func TestTranslationDeferredOriginal(t *testing.T) {
	for _, mode := range []string{"busy", "compacting", "edit during compaction"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			f := newFixtureWith(t, func(g *gate) Agent {
				if mode != "busy" {
					return &compactGate{gate: g}
				}
				return struct{ Agent }{g}
			}, func(a *App) {
				a.Secrets = dir
				a.ProcessText = func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation }
			})
			create(f)
			if mode != "busy" {
				setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
				f.must("session.compact", compactNow())
				f.started("compact")
			} else {
				f.must("session.send", send("working"))
				f.started("working")
			}
			p := keyless()
			p.Dialects = []string{translationDialect}
			f.must("provider.save", p)
			f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Provider: pid, Model: "small"}})
			f.must("session.send", send("保留这条"))
			if mode == "edit during compaction" {
				f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "en-US", Ai: "en", Provider: pid, Model: "small"}})
			} else {
				f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Disable: true})
			}
			entry := f.queue(sid)[0]
			if !stoppedDraft(entry) {
				t.Fatal("missing held draft")
			}
			run := &apppb.Unqueue{SessionId: sid, Id: entry.Id, Run: true, OriginalAttempt: entry.Translation.Attempt}
			f.must("queue.remove", run)
			after := f.queue(sid)
			if len(after) != 1 || after[0].Id != entry.Id || after[0].Text != entry.Text || after[0].GetTranslation().GetResult() != entry.Text || stoppedDraft(after[0]) {
				t.Fatal("accepted Send original but lost the decision when reading the queue again")
			}
			f.reject("conflict", "queue.remove", run)
			if mode == "edit during compaction" {
				edit := &apppb.EditQueued{SessionId: sid, Id: entry.Id, Attempt: after[0].Translation.Attempt, Text: "另一个版本"}
				f.must("queue.edit", edit)
				updated := f.queue(sid)[0]
				if !stoppedDraft(updated) || updated.Translation.Result != "" || updated.Translation.Attempt == edit.Attempt {
					t.Fatal("the original choice survived an edit")
				}
				run.OriginalAttempt = edit.Attempt
				f.reject("conflict", "queue.remove", run)
				f.agent.release <- nil
				f.waitIdle(sid)
				if queueOf(f.queue(sid)) != edit.Text || !f.queueIndex(sid).Paused || f.session(sid).Turns != 1 {
					t.Fatal("compaction released the edited original")
				}
				return
			}
			f.agent.release <- nil
			f.started(entry.Text)
			f.agent.release <- nil
			f.waitIdle(sid)
			if len(f.queue(sid)) != 0 || f.session(sid).Turns != 2 {
				t.Fatal("original was not delivered exactly once")
			}
		})
	}
}
