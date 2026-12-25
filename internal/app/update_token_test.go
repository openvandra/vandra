package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type countedUpdates struct {
	fakeUpdates
	checks, applied, forced atomic.Int32
}

func (u *countedUpdates) InspectUpdate(ctx context.Context, check bool) (UpdateInfo, string, *apppb.PlannedUpdate, error) {
	u.checks.Add(1)
	return u.fakeUpdates.InspectUpdate(ctx, check)
}
func (u *countedUpdates) ApplyUpdate(_ context.Context, p *apppb.PlannedUpdate) (UpdateInfo, error) {
	u.applied.Add(1)
	if p.Force {
		u.forced.Add(1)
	}
	return UpdateInfo{Version: "1", State: UpdateDownloading}, nil
}

func TestRetryDigest(t *testing.T) {
	updates := &refusingUpdates{}
	fixture := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Updates = updates })
	for _, digest := range []string{"", strings.Repeat("b", 64)} {
		args := mustMarshal(&apppb.InstallUpdate{RetryRefused: true, Force: true, RetrySha256: digest})
		if _, err := (updateInstaller{fixture.app}).Query(fixture.ctx, keywire.Peer{}, args); err == nil || updates.installs != 0 {
			t.Fatalf("accepted retry for %q: %v", digest, err)
		}
	}
}

type withdrawnUpdates struct{ countedUpdates }

func (u *withdrawnUpdates) InspectUpdate(context.Context, bool) (UpdateInfo, string, *apppb.PlannedUpdate, error) {
	return UpdateInfo{Version: "1", Available: "2", AvailableSHA256: strings.Repeat("a", 64), AvailableRefused: true}, "linux-amd64", nil, nil
}

func TestUpdateTokenWithdrawnOffer(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Updates = &withdrawnUpdates{} })
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
	code, out := one.api(loopback, token, updateCheckQuery, `{"operationId":"withdrawn"}`)
	if code != 200 || out["version"] != "1" || out["available"] != nil || out["availableSha256"] != nil || out["availableRefused"] != nil {
		t.Fatalf("withdrawn offer: %d %v", code, out)
	}
}

func TestUpdateTokenBatchSkipsRefused(t *testing.T) {
	local, remote := &countedUpdates{}, &refusingUpdates{}
	var first bool
	one, two, _, _ := newNodeFixtures(t, func(a *App) {
		if first {
			a.Updates = remote
		} else {
			a.Updates = local
			first = true
		}
	})
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
	code, out := one.api(loopback, token, updateAllCommand, `{"operationId":"all","force":true}`)
	results, _ := out["results"].([]any)
	if code != 200 || len(results) != 2 || remote.applied.Load() != 0 || local.applied.Load() != 1 {
		t.Fatalf("batch: %d %v", code, out)
	}
	row, _ := results[0].(map[string]any)
	if row["code"] != "refused" || row["node"] != two.app.selfID() {
		t.Fatalf("refusal: %v", row)
	}
}

func TestUpdateTokenImmediateRetry(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Updates = &refusingUpdates{} })
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
	code, out := one.api(loopback, token, updateInstallQuery, `{"operationId":"retry","node":"two","retryRefused":true,"retrySha256":"`+strings.Repeat("a", 64)+`"}`)
	if code != 200 || two.app.Updates.(*refusingUpdates).applied.Load() != 1 {
		t.Fatalf("immediate retry: %d %v", code, out)
	}
}

func TestUpdateTokenScopes(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Updates = &countedUpdates{} })
	const manage = apppb.TokenLevel_TOKEN_LEVEL_MANAGE
	for _, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_READ, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, apppb.TokenLevel_TOKEN_LEVEL_CONTROL} {
		token, _ := one.newToken(level, networkScope(), time.Hour)
		for _, method := range []string{updateCheckQuery, updateInstallQuery, updateAllCommand} {
			if code, out := one.api(loopback, token, method, `{"operationId":"deny"}`); code != http.StatusForbidden {
				t.Fatalf("%v %s: %d %v", level, method, code, out)
			}
		}
		if strings.Contains(one.mcp(loopback, token, listTools).Body.String(), "node_installUpdate") {
			t.Fatal("lower level offered installation")
		}
	}
	scoped, _ := sharedToken(one, two, manage, &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}})
	project, _ := one.newToken(manage, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: realDir(t.TempDir())}}}, time.Hour)
	session, _ := one.newToken(manage, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sidB}}, time.Hour)
	for _, token := range []string{project, session, scoped} {
		if code, out := one.api(loopback, token, updateAllCommand, `{"operationId":"all"}`); code != 403 {
			t.Fatalf("scoped updateAll: %d %v", code, out)
		}
		for _, method := range []string{updateCheckQuery, updateInstallQuery} {
			body := `{"operationId":"blocked"}`
			if token == scoped {
				body = `{"operationId":"blocked","node":"two"}`
			}
			if code, out := one.api(loopback, token, method, body); code != 403 {
				t.Fatalf("scope escape %s: %d %v", method, code, out)
			}
		}
	}
	if code, out := two.api(loopback, scoped, updateCheckQuery, `{"operationId":"inspect"}`); code != 200 || out["available"] != "2" {
		t.Fatalf("forwarded inspection: %d %v", code, out)
	}
	if one.app.Updates.(*countedUpdates).checks.Load() != 1 || two.app.Updates.(*countedUpdates).checks.Load() != 0 {
		t.Fatal("checked wrong Node")
	}
}

func TestUpdateManageMCPAndRetries(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Updates = &countedUpdates{} })
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
	local, remote := one.app.Updates.(*countedUpdates), two.app.Updates.(*countedUpdates)
	call := func(tool, args string) string {
		t.Helper()
		w := one.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
		var res struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Result.IsError || len(res.Result.Content) != 1 {
			t.Fatalf("%s: %s", tool, w.Body.String())
		}
		return res.Result.Content[0].Text
	}
	for range 2 {
		if out := call("node_checkUpdate", `{"operationId":"check"}`); !strings.Contains(out, "available") {
			t.Fatal(out)
		}
	}
	if local.checks.Load() != 1 || local.applied.Load() != 0 {
		t.Fatal("check repeated or installed")
	}
	for range 2 {
		call("node_installUpdate", `{"operationId":"single","node":"two"}`)
	}
	if remote.applied.Load() != 1 || local.applied.Load() != 0 {
		t.Fatal("remote install repeated or misrouted")
	}
	for range 2 {
		out := call("node_updateAll", `{"operationId":"all"}`)
		var result struct {
			Results []struct {
				Node, Code string
				Update     *struct{ Version string }
			}
		}
		if json.Unmarshal([]byte(out), &result) != nil || len(result.Results) != 2 || result.Results[0].Node != two.app.selfID() || result.Results[1].Node != one.app.selfID() || result.Results[0].Update == nil || result.Results[1].Update == nil {
			t.Fatal(out)
		}
	}
	if local.applied.Load() != 1 || remote.applied.Load() != 2 {
		t.Fatal("batch duplicated or skipped installs")
	}
	if code, out := one.api(loopback, token, updateAllCommand, `{"operationId":"all","force":true}`); code != 409 {
		t.Fatalf("operation reused with changed arguments: %d %v", code, out)
	}
	for _, body := range []string{`{}`, `{"operationId":"x","nodes":["other"]}`} {
		if code, out := one.api(loopback, token, updateAllCommand, body); code != 400 {
			t.Fatalf("bad arguments: %d %v", code, out)
		}
	}
}

func TestUpdateBatchRequiresExplicitConfirmation(t *testing.T) {
	u := &countedUpdates{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Updates = u })
	create(f)
	f.must("session.send", send("working"))
	f.started("working")
	for _, force := range []bool{false, true} {
		b, err := f.app.updateBatch(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.UpdateAll{OperationId: "wave", Force: force, Nodes: []string{f.app.selfID()}}))
		var result apppb.UpdateAllResult
		if err != nil || proto.Unmarshal(b, &result) != nil || len(result.Results) != 1 {
			t.Fatal(err)
		}
		row := result.Results[0]
		if !force && (row.Code != "running" || u.applied.Load() != 0) || force && (row.Update == nil || u.forced.Load() != 1) {
			t.Fatalf("force=%t: %v", force, row)
		}
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

type interruptedUpdates struct {
	countedUpdates
	interrupt func() error
}

func (u *interruptedUpdates) InspectUpdate(ctx context.Context, check bool) (UpdateInfo, string, *apppb.PlannedUpdate, error) {
	if u.checks.Load() == 0 {
		u.checks.Add(1)
		return UpdateInfo{}, "", nil, u.interrupt()
	}
	info, platform, plan, err := u.countedUpdates.InspectUpdate(ctx, check)
	info.State, info.Error = UpdateError, "previous failure"
	return info, platform, plan, err
}

func TestUpdateBatchCancelledDuringLastInspection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u := &interruptedUpdates{interrupt: func() error {
		cancel()
		return ctx.Err()
	}}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Updates = u })
	b, err := f.app.updateBatch(ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.UpdateAll{OperationId: "cancel"}))
	if !errors.Is(err, context.Canceled) || b != nil || u.applied.Load() != 0 {
		t.Fatalf("cancelled update returned %x, %v", b, err)
	}
}

func TestUpdateRetryAfterInspectionFailure(t *testing.T) {
	for _, method := range []string{updateCheckQuery, updateInstallQuery, updateAllCommand} {
		t.Run(method, func(t *testing.T) {
			one, two, _, _ := newNodeFixtures(t, func(a *App) {
				a.Updates = &interruptedUpdates{interrupt: func() error { return errors.New("manifest unavailable") }}
			})
			token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
			local, remote := one.app.Updates.(*interruptedUpdates), two.app.Updates.(*interruptedUpdates)
			body := `{"operationId":"retry","node":"two"}`
			failures := 1
			if method == updateAllCommand {
				body = `{"operationId":"retry"}`
				failures = 2
			}
			for range failures {
				if code, out := one.api(loopback, token, method, body); code != 500 {
					t.Fatalf("inspection failure: %d %v", code, out)
				}
			}
			for range 2 {
				if code, out := one.api(loopback, token, method, body); code != 200 {
					t.Fatalf("retry: %d %v", code, out)
				}
			}
			if remote.checks.Load() != 2 || (method != updateCheckQuery && remote.applied.Load() != 1) || (method == updateAllCommand && local.applied.Load() != 1) {
				t.Fatal("retry skipped a failed check or repeated a successful install")
			}
		})
	}
}
