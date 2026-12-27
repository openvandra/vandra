package app

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationSwitchDuringDelivery(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return endingSteerer{g} }, func(a *App) {
		a.Secrets = t.TempDir()
		a.ProcessText = func(_ context.Context, r *apppb.TextRequest) (string, error) {
			if r.Target == "ja" {
				return "続けて", nil
			}
			return "Continue", nil
		}
	})
	create(f)
	p := keyless()
	p.Dialects = []string{translationDialect}
	f.must("provider.save", p)
	set := func(lang string) {
		f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Ai: lang, Provider: pid, Model: "small"}})
	}
	set("en")
	f.must("session.send", send("First"))
	f.started("First")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "继续", Steer: true})
	f.steered("Continue")
	set("ja")
	f.agent.release <- nil
	f.started("続けて")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).Turns != 2 || len(f.queue(sid)) != 0 {
		t.Fatal("rejected delivery was not consumed exactly once")
	}
}

func TestTranslationSwitchInFlight(t *testing.T) {
	started := make(chan struct{})
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		if r.Target == "en" {
			close(started)
			<-ctx.Done()
			return "Late", nil
		}
		return "続けて", nil
	})
	f.must("session.send", send("继续"))
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal("not translating")
	}
	old := f.queueIndex(sid).Starting.Translation.Attempt
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Ai: "ja", Provider: pid, Model: "small"}})
	if f.queueIndex(sid).Starting.GetTranslation().GetAttempt() == old {
		t.Fatal("old worker can still publish")
	}
	f.started("続けて")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).Turns != 1 {
		t.Fatal("superseded attempt was delivered")
	}
}

func TestTranslationMixedTargetScripts(t *testing.T) {
	for lang, s := range map[string]string{"ja": "Use かな here", "ko": "Use 한글 here", "ru": "Type привет here", "ar": "Type مرحبا here"} {
		if !needsTranslation(s, "en", lang) {
			t.Errorf("missed prose in %s", s)
		}
	}
}

func TestTranslationAdjacentLiteralIntegrity(t *testing.T) {
	for _, pair := range [][2]string{{"请打开./a.go然后检查", "Open⟦0⟧then check"}, {"检查foo_bar再确认", "Check ⟦0⟧then confirm"}, {"检查@sam然后确认", "Check⟦0⟧ then confirm"}} {
		mask, restore := protectText(pair[0], nil)
		if got, err := restore(pair[1]); err == nil {
			t.Errorf("lost boundary for %q (%q): %q", pair[0], mask, got)
		}
	}
}
