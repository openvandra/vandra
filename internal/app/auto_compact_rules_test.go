package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestAutoCompactMatching(t *testing.T) {
	rules, err := autocompact.Parse("*/*=50%, */vendor/model=50000, gate/*=0, gate/vendor/model=80%", validAgentID, validModel)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		agent, model string
		window, want int64
	}{
		{"gate", "vendor/model", 200001, 160001}, {"gate", "vendor/model", 0, 0},
		{"gate", "other", 200000, 0}, {"other", "vendor/model", 0, 50000}, {"other", "other", 200000, 100000},
	} {
		target, ok := rules.Match(tc.agent, tc.model)
		if !ok || target.Limit(tc.window) != tc.want {
			t.Errorf("%+v: got %+v", tc, target)
		}
	}
	for _, bad := range []string{"gate=1", "gate/a=0%", "gate/a=101%", "gate/a=-1", "gate/a=1000001", "*/a=1, */a=2", "gate/*=1,", strings.Repeat("x", 4097)} {
		if _, err := autocompact.Parse(bad, validAgentID, validModel); err == nil {
			t.Errorf("accepted %.24s", bad)
		}
	}
}

func TestAutoCompactRulesConfigAndTrigger(t *testing.T) {
	f, g := idleFixture(t)
	node := func() *apppb.PluginDetail { return configInfo(t, f, autocompact.ID, "") }
	before := node()
	if _, err := configCall(f, "bad-rule", configEdit(before, `{"compactRules":"gate/*=101%","compactThreshold":42}`)); err == nil || node().Config.Revision != before.Config.Revision {
		t.Fatal("invalid rule changed settings")
	}
	configApply(t, f, "rules", configEdit(before, `{"compactRules":"gate/*=80%"}`), false)
	setCompactSession(f, func(s *apppb.Session) { s.CompactWindow = 250000 })
	session := func() *apppb.PluginDetail { return configInfo(t, f, autocompact.ID, sid) }
	if got := configField(t, session().Config, "compactThreshold"); string(got.EffectiveJson) != "200000" {
		t.Fatal(got)
	}
	configApply(t, f, "off", configEdit(session(), `{"compactThreshold":0}`), false)
	f.send(sid, "off")
	f.started("off")
	g.release <- nil
	f.waitIdle(sid)
	configApply(t, f, "restore-rule", configEdit(session(), "", "compactThreshold"), false)
	f.send(sid, "match")
	f.started("match")
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	configApply(t, f, "clear-rules", configEdit(node(), "", "compactRules"), false)
	if got := configField(t, session().Config, "compactThreshold"); string(got.EffectiveJson) != "175000" {
		t.Fatal(got)
	}
}

func TestAutoCompactResolveWindowAndReportedModel(t *testing.T) {
	f, _ := idleFixture(t)
	s := f.session(sid)
	r := SessionRef{Model: "small"}
	compactLaunch(s, &r, autocompact.Target{Percent: 80}, true)
	if !r.IdleCompact || r.IdleCompactThreshold != 0 {
		t.Fatal("unresolved percentage released management or guessed a target")
	}
	resolveCompactLaunch(f.ctx, compactModelGate{}, &r)
	if !r.IdleCompact || r.IdleCompactThreshold != 160000 {
		t.Fatal(r.IdleCompactThreshold)
	}
	configApply(t, f, "model", configEdit(configInfo(t, f, autocompact.ID, ""), `{"compactRules":"gate/small=60%"}`), false)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		record := &apppb.Turn{}
		reading := compactReading{model: "small", window: 200000}
		if err := reading.finishPolicy(tx, s, record); err != nil {
			return err
		}
		if record.GetCompactThreshold() != 120000 {
			t.Error(record.GetCompactThreshold())
		}
		if compactModel(s) != "small" {
			t.Fatal("default model missing from the next launch")
		}
		s.CompactBlocked = true
		if err := (compactReading{model: "large"}).finishPolicy(tx, s, record); err != nil {
			return err
		}
		if s.CompactBlocked || s.CompactWindow != 0 || record.GetCompactThreshold() != autocompact.Default {
			t.Fatal("changed default model reused the previous window or rule")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
