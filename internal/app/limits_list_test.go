package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func readPlans(t *testing.T, f *fixture, token string) map[string]map[string]any {
	t.Helper()
	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"limits_list","arguments":{}}}`)
	var answer struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.Result.IsError || len(answer.Result.Content) != 1 {
		t.Fatalf("limits_list: %s", w.Body)
	}
	raw := answer.Result.Content[0].Text
	var out struct{ Providers []map[string]any }
	if json.Unmarshal([]byte(raw), &out) != nil || out.Providers == nil || strings.Contains(raw, "private.invalid") {
		t.Fatalf("invalid or private plan: %s", raw)
	}
	rows := map[string]map[string]any{}
	for _, row := range out.Providers {
		rows[row["id"].(string)] = row
	}
	return rows
}

func TestLimitsListExit(t *testing.T) {
	host := exitHost(t)
	now := time.Now()
	w := syntheticWindow("seven_day_overage_included", "gate")
	w.UsedFraction = proto.Float64(1.25)
	w.Kind = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK
	w.Label, w.Group = "account@private.invalid", "private.invalid"
	w.ResetsAtMs = now.Add(time.Hour).UnixMilli()
	w.ObservedAtMs = now.Add(-2 * time.Hour).UnixMilli()
	if err := host.srv.Update(host.ctx, func(tx state.Tx) error {
		return putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", RefreshFailedAtMs: now.UnixMilli(), Windows: []*apppb.LimitWindow{w, syntheticWindow("five_hour", "gate"), syntheticWindow("seven_day", "caller")}})
	}); err != nil {
		t.Fatal(err)
	}
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	row := readPlans(t, f, token)[p.Id]
	if row["loginStatus"] != "unknown" || row["lastRefreshError"] != "collection_failed" || row["lastAttemptAtMs"] != strconv.FormatInt(now.UnixMilli(), 10) || row["name"] != p.Name || row["isExit"] != true || row["availability"] != "available" {
		t.Fatalf("Exit provider: %v", row)
	}
	windows := row["windows"].([]any)
	if len(windows) != 2 {
		t.Fatalf("unexpected windows: %v", windows)
	}
	got := windows[0].(map[string]any)
	if got["group"] != got["groupId"] || !strings.HasPrefix(got["group"].(string), "group-") || windows[1].(map[string]any)["group"] != "" || got["id"] != w.Id || got["usedFraction"] != 1.25 || got["resetsAtMs"] != strconv.FormatInt(w.ResetsAtMs, 10) || got["observedAtMs"] != strconv.FormatInt(w.ObservedAtMs, 10) || got["freshness"] != "stale" || windows[1].(map[string]any)["freshness"] != "fresh" {
		t.Fatalf("windows: %v", windows)
	}
	f.app.exitOff.Store(true)
	if readPlans(t, f, token)[p.Id] != nil {
		t.Fatal("disabled Exit visible")
	}
	f.app.exitOff.Store(false)
	dropExit(host)
	if err := f.app.refreshExitEngines(f.ctx, p.ExitId); err == nil {
		t.Fatal("offline Exit answered")
	}
	row = readPlans(t, f, token)[p.Id]
	if row["lastRefreshError"] != "exit_unreachable" || row["lastAttemptAtMs"] == nil || row["availability"] != "offline" || len(row["windows"].([]any)) != 0 {
		t.Fatalf("offline: %v", row)
	}
}

func TestLimitsListCompatibility(t *testing.T) {
	host := exitHost(t)
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, tc := range []struct {
		reports, hasData bool
		want             string
	}{
		{true, false, "unknown"}, {false, false, "unsupported"}, {false, true, "available"},
	} {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			rec, err := loadExitOffer(tx, p.ExitId)
			if err != nil {
				return err
			}
			rec.Engines.ReportsLimits = tc.reports
			if tc.hasData {
				rec.Engines.Limits = []*apppb.ProviderLimits{{Provider: "home:gate", Windows: []*apppb.LimitWindow{syntheticWindow("five_hour", "gate")}}}
			}
			return putMessage(tx, exitOffers, p.ExitId, rec)
		}); err != nil {
			t.Fatal(err)
		}
		row := readPlans(t, f, token)[p.Id]
		if row["availability"] != tc.want || (len(row["windows"].([]any)) > 0) != tc.hasData {
			t.Fatalf("%+v: %v", tc, row)
		}
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, sharePrivate, "exit-usage/"+p.ExitId, &apppb.ExitStatus{Id: p.ExitId, Reachability: "revoked"})
	}); err != nil {
		t.Fatal(err)
	}
	if readPlans(t, f, token)[p.Id] != nil {
		t.Fatal("revoked Exit visible")
	}
}

func TestLimitsListLocalAndLendingPolicy(t *testing.T) {
	f, _ := newMessagingFixture(t, withBridges(t), func(a *App) {
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: &scopedAccountEngine{a.agent("gate").(*caller)}}, "")
	})
	f.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Synthetic", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret, Local: true})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, p := range []*Provider{nil, {ID: account, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}} {
			if err := observeLimits(tx, "claude", p, "", []*apppb.LimitWindow{syntheticWindow("codex_spark:primary", "claude")}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	rows := readPlans(t, f, token)
	for _, id := range []string{"home:claude", account} {
		if row := rows[id]; row["isExit"] != false || row["availability"] != "available" {
			t.Fatalf("%s: %v", id, row)
		}
	}
	if plans := f.app.ExitPolicy(f.ctx)[0].Plans; len(plans) != 2 || plans[0].Windows[0].Id != "codex_spark:primary" {
		t.Fatalf("policy: %v", plans)
	}
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "claude", Off: proto.Bool(true)})
	if plans := f.app.ExitPolicy(f.ctx)[0].Plans; len(plans) != 1 || plans[0].Provider != account {
		t.Fatalf("disabled sign-in: %v", plans)
	}
}

func TestLimitsListObservations(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		age   time.Duration
		reset int64
		want  apppb.ListedWindow_Freshness
	}{
		{time.Hour, 0, apppb.ListedWindow_fresh},
		{time.Hour + time.Millisecond, 0, apppb.ListedWindow_stale},
		{0, now.UnixMilli(), apppb.ListedWindow_stale},
		{-23 * time.Hour, 0, apppb.ListedWindow_stale},
		{-time.Minute, 0, apppb.ListedWindow_fresh},
		{-MaxLimitClockSkew, 0, apppb.ListedWindow_fresh},
		{-MaxLimitClockSkew - time.Millisecond, 0, apppb.ListedWindow_stale},
	} {
		plan := &apppb.ListedPlan{}
		addListedWindow(plan, &apppb.LimitWindow{ObservedAtMs: now.Add(-tc.age).UnixMilli(), ResetsAtMs: tc.reset}, now)
		if w := plan.Windows[0]; w.Freshness != tc.want || w.UsedFraction != nil {
			t.Errorf("%+v: %v", tc, w)
		}
	}
}

func TestLimitsDoNotFollowAnotherSignIn(t *testing.T) {
	for _, viaProbe := range []bool{false, true} {
		a := New(Offered{ID: "gate", Name: "Gate", Agent: accountedGate{gate: &gate{}, account: func(context.Context) (*apppb.AgentAccount, error) { return &apppb.AgentAccount{Label: "Second"}, nil }}})
		srv := openState(a, memStore())
		t.Cleanup(func() { _ = srv.Close() })
		if err := srv.Update(t.Context(), func(tx state.Tx) error {
			if err := saveAccount(tx, "gate", &apppb.AgentAccount{Label: "First"}, nil); err != nil {
				return err
			}
			if err := observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{syntheticWindow("five_hour", "gate")}); err != nil {
				return err
			}
			if viaProbe {
				return nil
			}
			return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "Second"}, nil)
		}); err != nil {
			t.Fatal(err)
		}
		if viaProbe {
			a.probeAccount(t.Context(), a.gens.currentOf("gate"))
		}
		if _, ok, err := srv.Get(t.Context(), limits, "home:gate"); err != nil || ok {
			t.Fatalf("previous plan after probe=%v: %v %v", viaProbe, ok, err)
		}
	}

}

func TestLimitsListNamedExitHidesHostAccount(t *testing.T) {
	host := exitHost(t)
	host.app.gens.register(Offered{ID: "claude", Name: "Claude", Agent: &scopedAccountEngine{host.app.agent("gate").(*caller)}}, "")
	host.must("provider.save", &apppb.SaveProvider{Id: account, Name: "host@private.invalid", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret, Local: true})
	host.offer = host.offerFor(t, &apppb.ExitEntry{Agent: "claude", Provider: account})
	if err := host.srv.Update(host.ctx, func(tx state.Tx) error {
		if err := observeLimits(tx, "claude", nil, "", []*apppb.LimitWindow{syntheticWindow("five_hour", "claude")}); err != nil {
			return err
		}
		return observeLimits(tx, "claude", &Provider{ID: account, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}, "", []*apppb.LimitWindow{syntheticWindow("seven_day", "claude")})
	}); err != nil {
		t.Fatal(err)
	}
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	rows := readPlans(t, f, token)
	rec, ok, err := f.srv.Get(f.ctx, exitOffers, p.ExitId)
	if err != nil || !ok || strings.Contains(string(rec.Data), "private.invalid") {
		t.Fatal("missing listing or private account name on wire")
	}
	if p.Id == account || rows[account] != nil || rows[p.Id]["availability"] != "available" {
		t.Fatalf("mapped plan: %v", rows)
	}
	windows := rows[p.Id]["windows"].([]any)
	if len(windows) != 1 || windows[0].(map[string]any)["id"] != "seven_day" {
		t.Fatalf("unlent sign-in: %v", windows)
	}
}

func TestLimitsListSkipsMissingExit(t *testing.T) {
	f := newProvidedFixture(t)
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{testWindow("weekly")}); err != nil {
			return err
		}
		return putMessage(tx, providers, pid, &apppb.Provider{Id: pid, Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Engine: "gate", ExitId: "absent"})
	}))
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	if rows := readPlans(t, f, token); rows[pid] != nil || rows["home:gate"] == nil {
		t.Fatalf("plans: %v", rows)
	}
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Put(exits, "absent", []byte{0xff}) }))
	if _, err := (limitsLister{f.app}).Query(f.ctx, keywire.Peer{}, nil); err == nil {
		t.Fatal("malformed Exit was ignored")
	}
}

func TestSignOutInvalidatesHomePlan(t *testing.T) {
	a := New(Offered{ID: "claude", Name: "Synthetic", Agent: accountedGate{gate: &gate{}, account: func(context.Context) (*apppb.AgentAccount, error) { return nil, ErrSignedOut }}})
	srv := openState(a, memStore())
	defer func() { _ = srv.Close() }()
	observe := func() {
		limitsMust(t, srv.Update(t.Context(), func(tx state.Tx) error {
			return observeLimits(tx, "claude", nil, "", []*apppb.LimitWindow{testWindow("weekly")})
		}))
	}
	observe()
	a.probeAccount(t.Context(), a.gens.currentOf("claude"))
	if _, ok, err := srv.Get(t.Context(), limits, "home:claude"); err != nil || ok {
		t.Fatalf("signed-out plan: %v %v", ok, err)
	}
	// Even a read started with the new version cannot publish while signed out.
	limitsMust(t, a.bridgeLimits("claude", nil)(t.Context(), []*apppb.LimitWindow{testWindow("weekly")}))
	if _, ok, err := srv.Get(t.Context(), limits, "home:claude"); err != nil || ok {
		t.Fatalf("accepted a signed-out observation: %v %v", ok, err)
	}
	b, err := (limitsLister{a}).Query(t.Context(), keywire.Peer{}, nil)
	limitsMust(t, err)
	var plans apppb.ListedLimits
	limitsMust(t, proto.Unmarshal(b, &plans))
	policy := a.ExitPolicy(t.Context())[0]
	if len(plans.Providers) != 0 || policy.Own || policy.HomeVersion == "" {
		t.Fatalf("signed out account still offered: %v", plans.Providers)
	}
}

func TestLimitsListGroupsAcrossReset(t *testing.T) {
	f, _ := newMessagingFixture(t, withBridges(t))
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for i, suffix := range []string{"", " renamed"} {
		var windows []*apppb.LimitWindow
		groups := map[string]string{"gemini": "Gemini Models" + suffix, "3p": "Claude and GPT models" + suffix}
		for family, name := range groups {
			for _, period := range []string{"weekly", "5h"} {
				w := groupWindow(family+"-"+period, name)
				if period == "5h" {
					w.Kind = apppb.LimitKind_LIMIT_KIND_FIVE_HOUR
				}
				w.ResetsAtMs = time.Now().Add(time.Duration(i+1) * time.Hour).UnixMilli()
				windows = append(windows, w)
			}
		}
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return observeLimits(tx, "gate", nil, "", windows) }))
		got := readPlans(t, f, token)["home:gate"]["windows"].([]any)
		if len(got) != 4 {
			t.Fatal(got)
		}
		for _, item := range got {
			w := item.(map[string]any)
			family, _, _ := strings.Cut(w["id"].(string), "-")
			if w["groupId"] != family || w["group"] != groups[family] {
				t.Fatal(w)
			}
		}
	}
}

func TestLimitsListFractionPresence(t *testing.T) {
	f, _ := newMessagingFixture(t, withBridges(t))
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, fraction := range []*float64{nil, proto.Float64(0), proto.Float64(1.25)} {
		w := syntheticWindow("five_hour", "gate")
		w.UsedFraction = fraction
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{w}) }))
		window := readPlans(t, f, token)["home:gate"]["windows"].([]any)[0].(map[string]any)
		got, ok := window["usedFraction"]
		if ok != (fraction != nil) || ok && got != *fraction || window["status"] != "LIMIT_STATUS_UNSPECIFIED" {
			t.Fatal(window)
		}
	}
}

func TestLimitsListFailedReadPreservesObservation(t *testing.T) {
	f, c := newMessagingFixture(t, withBridges(t))
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	read := func(windows []*apppb.LimitWindow, err error) map[string]any {
		reader := &planGate{gate: c.gate, windows: windows, err: err}
		f.app.gens.register(Offered{ID: "gate", Agent: reader}, "")
		f.app.readPlan(f.ctx, "gate", "", false)
		return readPlans(t, f, token)["home:gate"]
	}
	windows := []*apppb.LimitWindow{testWindow("weekly")}
	before := read(windows, nil)
	failed := read(nil, errors.New("account@private.invalid"))
	if failed["availability"] != "available" || failed["lastRefreshError"] != "collection_failed" || failed["lastAttemptAtMs"] == nil || failed["windows"].([]any)[0].(map[string]any)["observedAtMs"] != before["windows"].([]any)[0].(map[string]any)["observedAtMs"] {
		t.Fatal(failed)
	}
	if skipped := read(nil, nil); skipped["lastAttemptAtMs"] != failed["lastAttemptAtMs"] {
		t.Fatal(skipped)
	}
	if recovered := read(windows, nil); recovered["lastAttemptAtMs"] != nil || recovered["lastRefreshError"] != nil {
		t.Fatal(recovered)
	}
}

func TestLimitsListShowsEventAndDropTimes(t *testing.T) {
	f := newProvidedFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	bridge := f.app.bridgeLimits("gate", nil)
	// An event of status alone shows that the agent reports, and no drop.
	limitsMust(t, bridge(f.ctx, nil))
	home := readPlans(t, f, token)["home:gate"]
	if home == nil || home["eventAtMs"] == nil || home["droppedAtMs"] != nil {
		t.Fatalf("status-only event: %v", home)
	}
	limitsMust(t, bridge(f.ctx, []*apppb.LimitWindow{UnreadLimitWindow("five_hour")}))
	home = readPlans(t, f, token)["home:gate"]
	if windows, _ := home["windows"].([]any); home["droppedAtMs"] == nil || len(windows) != 0 {
		t.Fatalf("dropped window: %v", home)
	}
}
