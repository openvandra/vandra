package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
)

// pluginFixture is a single Node whose command line is device cli, with
// sticky asking for a permission of each tier.
func pluginFixture(t *testing.T) (*fixture, keywire.Key) {
	t.Helper()
	d := newFakeDevices()
	cli := peerOf(7, keywire.RoleMember).Key
	d.stand(cli.String(), "member")
	// The fixture's own calls, tokens' making among them, come from the
	// zero key.
	d.stand(keywire.Peer{}.Key.String(), "member")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = d })
	p := loadedPlugins(t, f)
	in, err := plugin.LoadInstance(f.ctx, p.reg, "sticky")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := p.reg.Get(f.ctx, registrar.InstancePrefix+"sticky")
	in.Permissions = []plugin.Request{{Name: "content.read"}, {Name: "autonomous"}, {Name: "api.manage"}}
	b, _ := json.Marshal(in)
	if _, err := p.reg.Commit(f.ctx, registrar.Command{Kind: registrar.KindInstance, Key: e.Key, IfRevision: e.Revision, Value: b,
		Instance: "sticky", Generation: in.Generation.String()}); err != nil {
		t.Fatal(err)
	}
	return f, cli
}

// asCLI calls name as the Node's command line, answering the answer's
// fields or the error's code.
func asCLI(t *testing.T, f *fixture, cli keywire.Key, name, body string) (map[string]any, string) {
	t.Helper()
	out, err := f.app.CallAsDevice(f.ctx, cli, name, []byte(body))
	if err != nil {
		code, _, _ := strings.Cut(err.Error(), ":")
		return nil, code
	}
	var m map[string]any
	if len(out) > 0 {
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
	}
	return m, ""
}

func TestPluginMethodsKeepToTheirCallers(t *testing.T) {
	f, _ := pluginFixture(t)
	read, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	manage, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	here := &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{Node: f.app.selfID()}}}
	nodeManage, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, here, time.Hour)
	project, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: realDir(t.TempDir())}}}, time.Hour)
	sticky := `{"instance":"sticky"}`

	if code, out := f.api(loopback, read, pluginListQuery, `{}`); code != http.StatusOK || !strings.Contains(pluginJSON(out), `"sticky"`) {
		t.Fatalf("READ token list: %d %v", code, out)
	}
	if code, _ := f.api(loopback, project, pluginListQuery, `{}`); code != http.StatusForbidden {
		t.Errorf("project token listed plugins: %d", code)
	}
	// Widening is a person's act: no token enables or grants.
	for _, method := range []string{pluginEnableCommand, pluginGrantCommand} {
		if code, _ := f.api(loopback, manage, method, sticky); code < 400 {
			t.Errorf("MANAGE token %s: %d", method, code)
		}
	}
	if code, _ := f.api(loopback, control, pluginDisable, sticky); code != http.StatusForbidden {
		t.Errorf("CONTROL token disabled: %d", code)
	}
	for _, tok := range []string{nodeManage, project} {
		if code, _ := f.api(loopback, tok, pluginDisable, sticky); code != http.StatusForbidden {
			t.Errorf("token without Network scope disabled: %d", code)
		}
	}
	if code, out := f.api(loopback, nodeManage, pluginRestart, sticky); code != http.StatusOK {
		t.Errorf("Node MANAGE token restart: %d %v", code, out)
	}
	if code, out := f.api(loopback, manage, pluginDisable, sticky); code != http.StatusOK {
		t.Fatalf("MANAGE token disable: %d %v", code, out)
	}
	// A disabled plugin is not restarted.
	if code, _ := f.api(loopback, manage, pluginRestart, sticky); code == http.StatusOK {
		t.Error("restarted while disabled")
	}
	// An instance this Node does not host yet is not changed; a token
	// narrowing an agent also confirms it stops one.
	if code, out := f.api(loopback, manage, pluginDisable, `{"instance":"claude"}`); code != http.StatusBadRequest {
		t.Errorf("agent disabled without confirm: %d %v", code, out)
	}
	if code, out := f.api(loopback, manage, pluginDisable, `{"instance":"claude","confirm":"stops agent"}`); code != http.StatusServiceUnavailable {
		t.Errorf("agent not hosted: %d %v", code, out)
	}
}

func TestPluginGrantTiersFromTheCommandLine(t *testing.T) {
	f, cli := pluginFixture(t)
	grant := func(body string) (map[string]any, string) { return asCLI(t, f, cli, pluginGrantCommand, body) }
	if _, code := grant(`{"instance":"sticky","permission":"content.read"}`); code != "" {
		t.Fatalf("standard grant: %s", code)
	}
	// Elevated: the risk first, nothing granted; then the id typed.
	out, code := grant(`{"instance":"sticky","permission":"autonomous"}`)
	if code != "" || out["tier"] != "elevated" || out["risk"] == nil {
		t.Fatalf("elevated without typing: %v %s", out, code)
	}
	if granted(t, f, cli, "autonomous") {
		t.Fatal("elevated granted untyped")
	}
	if _, code := grant(`{"instance":"sticky","permission":"autonomous","typed":"stick"}`); code != "invalid" {
		t.Errorf("elevated mistyped: %q", code)
	}
	if _, code := grant(`{"instance":"sticky","permission":"autonomous","typed":"sticky"}`); code != "" {
		t.Fatalf("elevated typed: %s", code)
	}
	// Critical: proposed, then confirmed once with the id typed; a day.
	out, code = grant(`{"instance":"sticky","permission":"api.manage","permanent":true}`)
	proposal, _ := out["proposal"].(string)
	if code != "" || proposal == "" {
		t.Fatalf("critical proposal: %v %s", out, code)
	}
	if _, code := grant(`{"instance":"sticky","permission":"api.manage","proposal":"` + proposal + `","typed":"sticky"}`); code != "invalid" {
		t.Errorf("permanence not typed again: %q", code)
	}
	if _, code := grant(`{"instance":"sticky","permission":"api.manage","proposal":"` + proposal + `","typed":"sticky","permanent":true}`); code != "not_found" {
		t.Errorf("a used proposal confirmed again: %q", code)
	}
	out, _ = grant(`{"instance":"sticky","permission":"api.manage"}`)
	out, code = grant(`{"instance":"sticky","permission":"api.manage","proposal":"` + out["proposal"].(string) + `","typed":"sticky"}`)
	if code != "" {
		t.Fatalf("critical confirmed: %s", code)
	}
	if exp, _ := out["expiresMs"].(string); exp == "" {
		t.Errorf("critical grant without its day: %v", out)
	}
	if !granted(t, f, cli, "api.manage") {
		t.Error("critical grant missing")
	}
	if _, code := asCLI(t, f, cli, pluginRevoke, `{"instance":"sticky","permission":"api.manage"}`); code != "" {
		t.Fatalf("revoke: %s", code)
	}
	info, _ := asCLI(t, f, cli, pluginInfoQuery, `{"instance":"sticky"}`)
	if !strings.Contains(pluginJSON(info), `"revoked":true`) {
		t.Errorf("revoke not shown: %v", info)
	}
}

func TestPluginEnableNeedsTheConsensusGroupWithOtherNodes(t *testing.T) {
	one, _, _, _ := newNodeFixtures(t)
	p := loadedPlugins(t, one)
	cli := plugin.Device{Key: "c1", Member: true}
	if _, _, err := p.grants.Disable(one.ctx, "sticky", plugin.Caller{Device: &cli}); err != nil {
		t.Fatalf("disable with other Nodes: %v", err)
	}
	_, err := one.app.enablePlugin(one.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.EnablePlugin{Instance: "sticky"}))
	if err == nil || !strings.Contains(err.Error(), "consensus group") {
		t.Fatalf("enable with other Nodes: %v", err)
	}
}

func granted(t *testing.T, f *fixture, cli keywire.Key, perm string) bool {
	t.Helper()
	info, code := asCLI(t, f, cli, pluginInfoQuery, `{"instance":"sticky"}`)
	if code != "" {
		t.Fatal(code)
	}
	return strings.Contains(pluginJSON(info), `"permission":"`+perm+`"`)
}

func pluginJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPluginGrantBindsConfirmation(t *testing.T) {
	f, cli := pluginFixture(t)
	grant := func(m map[string]any) (map[string]any, string) {
		return asCLI(t, f, cli, pluginGrantCommand, pluginJSON(m))
	}
	for key, value := range map[string]any{"permission": "content.read", "scopeKind": "session", "scopeId": "B", "forMs": 2000, "maxAgeMs": 1, "after": map[string]int{"N": 1}} {
		m := map[string]any{"instance": "sticky", "permission": "api.manage", "scopeKind": "node", "scopeId": "A", "forMs": 1000}
		out, code := grant(m)
		if code != "" || out["proposal"] == nil {
			t.Fatal(out, code)
		}
		m["proposal"], m["typed"], m[key] = out["proposal"], "sticky", value
		if _, code := grant(m); code != "invalid" || granted(t, f, cli, "api.manage") {
			t.Fatalf("edited %s: %s", key, code)
		}
	}
	for _, ms := range []int64{-1, 0, 999, 9223372036855} {
		if _, code := grant(map[string]any{"instance": "sticky", "permission": "autonomous", "typed": "sticky", "forMs": ms}); code != "invalid" {
			t.Errorf("duration %d: %s", ms, code)
		}
	}
	if _, code := grant(map[string]any{"instance": "sticky", "permission": "content.read", "scopeId": "A"}); code != "invalid" {
		t.Fatal("scope widened")
	}
}

func TestPluginOpReadsOnlyOwnOutcome(t *testing.T) {
	f, cli := pluginFixture(t)
	if _, err := f.app.CallAsDevice(WithOp(f.ctx, "run.1"), cli, pluginRestart, []byte(`{"instance":"sticky"}`)); err != nil {
		t.Fatal(err)
	}
	if out, code := asCLI(t, f, cli, pluginOpQuery, `{"op":"run.1"}`); code != "" || out["method"] != pluginRestart || out["status"] != "accepted" {
		t.Fatal(code, out)
	}
	if _, code := asCLI(t, f, keywire.Key{}, pluginOpQuery, `{"op":"run.1"}`); code != "not_found" {
		t.Fatal(code)
	}
	for _, arg := range []string{`"ack":true`, `"node":"remote"`, `"principal":"other"`} {
		if _, code := asCLI(t, f, cli, pluginOpQuery, `{"op":"run.1",`+arg+`}`); code == "" {
			t.Fatal(arg)
		}
	}
	tok, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	other, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, key := range []string{"run/1", "run:1", strings.Repeat("a", 65)} {
		if code, _ := f.api(loopback, tok, pluginRestart, `{"instance":"sticky"}`, "Idempotency-Key", key); code != 400 {
			t.Fatal(code)
		}
		if code, _ := f.api(loopback, tok, pluginOpQuery, pluginJSON(map[string]any{"op": key})); code != 400 {
			t.Fatal(code)
		}
		if _, err := f.app.CallAsDevice(WithOp(f.ctx, key), cli, pluginRestart, []byte(`{"instance":"sticky"}`)); err == nil {
			t.Fatal(key)
		}
	}
	if code, out := f.api(loopback, tok, pluginRestart, `{"instance":"sticky"}`, "Idempotency-Key", "run.1"); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := f.api(loopback, tok, pluginOpQuery, `{"op":"run.1"}`); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := f.api(loopback, other, pluginOpQuery, `{"op":"run.1"}`); code != 404 {
		t.Fatal(code)
	}
}

func TestPluginLostCallAcknowledgement(t *testing.T) {
	f, cli := pluginFixture(t)
	host := loadedPlugins(t, f)
	principal := hex.EncodeToString(cli[:])
	id := localCommandID(WithOp(f.ctx, "lost"))
	op := hex.EncodeToString(id[:])
	instance, err := plugin.LoadInstance(f.ctx, host.reg, "sticky")
	if err != nil {
		t.Fatal(err)
	}
	intent := registrar.Proposal{Principal: principal, Op: op, At: time.Now().UnixMilli(), Command: registrar.Command{Method: pluginRestart, Key: "sticky", Kind: registrar.KindDispatch, Generation: instance.Generation.String(), Call: "call"}}
	if _, err := host.local.Write(f.ctx, intent); err != nil {
		t.Fatal(err)
	}
	if err := f.app.loadPlugins(f.ctx); err != nil {
		t.Fatal(err)
	}
	query := map[string]any{"op": "lost", "node": f.app.selfID()}
	if out, code := asCLI(t, f, cli, pluginOpQuery, pluginJSON(query)); code != "" || out["status"] != registrar.Unknown || out["call"] != "call" {
		t.Fatal(out, code)
	}
	query["principal"] = principal
	before := len(f.rows(audit))
	if out, code := asCLI(t, f, keywire.Key{}, pluginOpQuery, pluginJSON(query)); code != "" || out["status"] != registrar.Unknown || len(f.rows(audit)) != before+1 {
		t.Fatal(out, code)
	}
	delete(query, "principal")
	query["ack"] = true
	if _, code := asCLI(t, f, keywire.Key{}, pluginOpQuery, pluginJSON(query)); code != "not_found" {
		t.Fatal(code)
	}
	for range 2 {
		if out, code := asCLI(t, f, cli, pluginOpQuery, pluginJSON(query)); code != "" || out["code"] != "acknowledged" {
			t.Fatal(out, code)
		}
	}
	query["principal"] = principal
	if out, code := asCLI(t, f, keywire.Key{}, pluginOpQuery, pluginJSON(query)); code != "forbidden" {
		t.Fatal(out, code)
	}
	if _, err := f.app.forwardPluginOp(f.ctx, keywire.Peer{}, mustMarshal(&apppb.ForwardPluginOp{Device: []byte{1}, Request: &apppb.ReadPluginOp{Op: "lost"}})); err == nil {
		t.Fatal("malformed device accepted")
	}
}

func TestPluginOpAtOwner(t *testing.T) {
	cli := peerOf(7, keywire.RoleMember).Key
	one, two, _, _ := newNodeFixtures(t, func(a *App) {
		devices := newFakeDevices()
		devices.stand(cli.String(), "member")
		devices.stand(keywire.Peer{}.Key.String(), "member")
		a.Devices = devices
	})
	loadedPlugins(t, one)
	loadedPlugins(t, two)
	if _, err := two.app.CallAsDevice(WithOp(two.ctx, "remote"), cli, pluginRestart, []byte(`{"instance":"sticky"}`)); err != nil {
		t.Fatal(err)
	}
	query := pluginJSON(map[string]any{"op": "remote", "node": two.app.selfID()})
	if out, code := asCLI(t, one, cli, pluginOpQuery, query); code != "" || out["status"] != registrar.Done || out["method"] != pluginRestart {
		t.Fatal(out, code)
	}
	if _, code := asCLI(t, one, keywire.Key{}, pluginOpQuery, query); code == "" {
		t.Fatal("another device read the result")
	}
	if _, code := asCLI(t, one, cli, pluginOpQuery, `{"op":"remote"}`); code != "not_found" {
		t.Fatal(code)
	}
}

func TestPluginSaveDuringDisable(t *testing.T) {
	f, cli := pluginFixture(t)
	p := loadedPlugins(t, f)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	keep := p.grants.Keep
	p.grants.Keep = func(h plugin.Held) error { close(entered); <-release; return keep(h) }
	go func() {
		_, err := f.app.CallAsDevice(f.ctx, cli, pluginDisable, []byte(`{"instance":"sticky"}`))
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("disable did not reach storage")
	}
	save := make(chan error, 1)
	go func() {
		_, err := f.app.CallAsDevice(f.ctx, cli, "router.save", []byte(`{"router":"sticky"}`))
		save <- err
	}()
	select {
	case err := <-save:
		close(release)
		if err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("save waited for disable storage")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPluginFailedRevokeAcrossRestart(t *testing.T) {
	f, cli := pluginFixture(t)
	if _, code := asCLI(t, f, cli, pluginGrantCommand, `{"instance":"sticky","permission":"content.read"}`); code != "" {
		t.Fatal(code)
	}
	p := loadedPlugins(t, f)
	p.grants.Keep = func(plugin.Held) error { return errNoPlugins }
	if _, code := asCLI(t, f, cli, pluginRevoke, `{"instance":"sticky","permission":"content.read"}`); code == "" {
		t.Fatal("acknowledged failed revoke")
	}
	for range 2 {
		grants, err := p.grants.GrantsOf(f.ctx, "sticky")
		if err != nil || len(grants) != 1 || grants[0].Revoked {
			t.Fatal(grants, err)
		}
		if err := f.app.loadPlugins(f.ctx); err != nil {
			t.Fatal(err)
		}
		p = loadedPlugins(t, f)
	}
}

func TestPluginGrantRequiresDurableAudit(t *testing.T) {
	f, cli := pluginFixture(t)
	body := map[string]any{"instance": "sticky", "permission": "api.manage"}
	grant := func() (map[string]any, string) { return asCLI(t, f, cli, pluginGrantCommand, pluginJSON(body)) }
	out, code := grant()
	if code != "" || out["proposal"] == nil {
		t.Fatal(code, out)
	}
	body["proposal"], body["typed"] = out["proposal"], "sticky"
	var prior []string
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var err error
		prior, err = ids(tx, audit)
		if err != nil {
			return err
		}
		return tx.Put(sharePrivate, audit, []byte("{"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, code := grant(); code == "" || granted(t, f, cli, "api.manage") {
		t.Fatal("grant survived failed audit")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveIDs(tx, audit, prior) }); err != nil {
		t.Fatal(err)
	}
	if _, code := grant(); code != "" || !granted(t, f, cli, "api.manage") {
		t.Fatalf("retry: %s", code)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		list, err := ids(tx, audit)
		if len(list) != len(prior)+1 {
			t.Errorf("audit records added: %d", len(list)-len(prior))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

type unavailableWriter struct{ registrar.Registrar }

func (unavailableWriter) Commit(context.Context, registrar.Command) (registrar.Revision, error) {
	return registrar.Revision{}, registrar.ErrUnavailable
}

func TestPluginDisableRequiresOneDurableWrite(t *testing.T) {
	f, cli := pluginFixture(t)
	p := loadedPlugins(t, f)
	p.grants.Registrar = unavailableWriter{p.reg}
	p.grants.Keep = func(plugin.Held) error { return errors.New("disk full") }
	_, err := f.app.CallAsDevice(WithOp(f.ctx, "stop"), cli, pluginDisable, []byte(`{"instance":"sticky"}`))
	if err == nil || !strings.Contains(err.Error(), "in memory only") {
		t.Fatal(err)
	}
	if _, err := p.grants.Enabled(f.ctx, "sticky"); !errors.Is(err, plugin.ErrDisabled) || f.rows(routersName)["sticky"] != nil {
		t.Fatal("disable fence lost", err)
	}
	if out, code := asCLI(t, f, cli, pluginOpQuery, `{"op":"stop"}`); code != "" || out["status"] != "rejected" {
		t.Fatal(code, out)
	}
}
