package app

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/dynamicpb"
)

func configInfo(t *testing.T, f *fixture, instance, id string) *apppb.PluginDetail {
	t.Helper()
	m := &apppb.ReadPlugin{Instance: instance, SessionId: id}
	if id != "" {
		m.Scope = "session"
	}
	b, err := f.srv.Call(f.ctx, keywire.Peer{Role: keywire.RoleMember}, state.KindQuery, [16]byte{}, pluginInfoQuery, mustMarshal(m))
	var d apppb.PluginDetail
	if err != nil || proto.Unmarshal(b, &d) != nil || d.Config == nil || d.Plugin.GetConfig().GetVersion() != 1 {
		t.Fatalf("no configuration for %s: %v %v", instance, err, &d)
	}
	return &d
}

func configField(t *testing.T, c *apppb.PluginConfig, name string) *apppb.PluginConfigField {
	t.Helper()
	for _, field := range c.GetFields() {
		if field.Name == name {
			return field
		}
	}
	t.Fatalf("missing %s in %v", name, c)
	return nil
}

func configEdit(d *apppb.PluginDetail, set string, unset ...string) *apppb.ConfigurePlugin {
	c := d.Config
	return &apppb.ConfigurePlugin{Instance: d.Plugin.Id, Generation: d.Plugin.Generation, Scope: c.Scope, SessionId: c.SessionId, Set: []byte(set), Unset: unset, SchemaRevision: c.SchemaRevision, ExpectedRevision: c.Revision, ParentRevision: c.ParentRevision}
}

func configCall(f *fixture, op string, m *apppb.ConfigurePlugin) (*apppb.ConfiguredPlugin, error) {
	b, err := f.srv.Call(f.ctx, keywire.Peer{Role: keywire.RoleMember}, state.KindCommand, localCommandID(WithOp(f.ctx, op)), pluginConfigure, mustMarshal(m))
	if err != nil {
		return nil, err
	}
	var out apppb.ConfiguredPlugin
	return &out, proto.Unmarshal(b, &out)
}

func configApply(t *testing.T, f *fixture, op string, m *apppb.ConfigurePlugin, conflict bool) *apppb.ConfiguredPlugin {
	t.Helper()
	out, err := configCall(f, op, m)
	if err != nil || out.Conflict != conflict || out.Revision == "" || conflict != (out.Current != nil) {
		t.Fatalf("%s: %v %v", op, err, out)
	}
	return out
}

func TestPluginConfigInheritanceAndLegacyWrites(t *testing.T) {
	f, _ := idleFixture(t)
	info := func(id string) *apppb.PluginDetail { return configInfo(t, f, autocompact.ID, id) }
	threshold := func(c *apppb.PluginConfig, local, effective, source, restore string) {
		t.Helper()
		v := configField(t, c, "compactThreshold")
		if string(v.LocalJson) != local || string(v.EffectiveJson) != effective || v.Source != source || string(v.RestoreJson) != restore {
			t.Fatalf("threshold: %v", v)
		}
	}
	node, session := info(""), info(sid)
	threshold(node.Config, "", "300000", "default", "300000")
	if node.Config.Revision != session.Config.ParentRevision {
		t.Fatal("parent revision does not identify the Node policy")
	}
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(180000)})
	old := configApply(t, f, "old", configEdit(node, `{"compactPriority":false}`), true)
	threshold(old.Current, "180000", "180000", "node", "300000")
	out := configApply(t, f, "parent", configEdit(session, `{"compactThreshold":0}`), true)
	threshold(out.Current, "", "180000", "node", "180000")
	node = info("")
	if v := configField(t, node.Config, "compactPriority"); v.LocalJson != nil || string(v.EffectiveJson) != "true" {
		t.Fatal(v)
	}
	result := configApply(t, f, "set", configEdit(info(sid), `{"compactThreshold":0,"compactPriority":false}`), false)
	session = info(sid)
	threshold(session.Config, "0", "0", "session", "180000")
	if s := f.session(sid); s.CompactThreshold == nil || s.GetCompactThreshold() != 0 || s.CompactPriority != "off" || session.Config.Revision != result.Revision {
		t.Fatal("session settings diverged")
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: proto.Int32(180000)})
	old = configApply(t, f, "clear", configEdit(session, "", "compactThreshold"), true)
	threshold(old.Current, "180000", "180000", "session", "180000")
	session = info(sid)
	configApply(t, f, "node", configEdit(node, `{"compactThreshold":0,"compactPriority":false}`), false)
	out = configApply(t, f, "moved", configEdit(session, "", "compactThreshold"), true)
	threshold(out.Current, "180000", "180000", "session", "0")
	configApply(t, f, "restore", configEdit(info(sid), "", "compactThreshold"), false)
	threshold(info(sid).Config, "", "0", "node", "0")
	if s := f.session(sid); s.CompactThreshold != nil || s.CompactPriority != "off" {
		t.Fatal("restore changed a sibling")
	}
	configApply(t, f, "factory", configEdit(info(""), "", "compactThreshold", "compactPriority"), false)
	threshold(info("").Config, "", "300000", "default", "300000")
	configApply(t, f, "priority", configEdit(info(sid), "", "compactPriority"), false)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		n, err := nodePolicy(tx)
		if err != nil {
			return err
		}
		if !n.GetEnabled() || n.GetCompactThreshold() != autocompact.Default || s.CompactPriority != "inherit" {
			t.Error("legacy readers lost defaults")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Even an intervening change back to the same value must be detected.
	session = info(sid)
	for _, n := range []int32{0, -1} {
		f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: &n})
	}
	configApply(t, f, "aba", configEdit(session, `{"compactThreshold":200}`), true)
}

func TestPluginConfigConcurrentAndReplay(t *testing.T) {
	f, _ := idleFixture(t)
	d := configInfo(t, f, autocompact.ID, "")
	m := configEdit(d, `{"compactThreshold":42000}`)
	type result struct {
		op  string
		out *apppb.ConfiguredPlugin
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, op := range []string{"first", "second"} {
		go func() {
			<-start
			out, err := configCall(f, op, m)
			results <- result{op, out, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil || loser.err != nil {
		t.Fatal(winner.err, loser.err)
	}
	if winner.out.Conflict {
		winner, loser = loser, winner
	}
	if winner.out.Conflict || !loser.out.Conflict || winner.out.Revision != loser.out.GetCurrent().GetRevision() || string(configField(t, loser.out.Current, "compactThreshold").LocalJson) != "42000" {
		t.Fatalf("competing edits: %v %v", winner.out, loser.out)
	}
	// Lose the reply, then reopen the same store before looking up the op.
	f.stop()
	f.restart()
	loadedPlugins(t, f)
	for _, r := range []result{winner, loser} {
		id := localCommandID(WithOp(f.ctx, r.op))
		for _, q := range []*apppb.ReadPluginOp{{Op: r.op}, {Node: f.app.selfID(), Op: r.op}, {CommandId: id[:]}} {
			b, err := f.app.pluginOp(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(q))
			var saved apppb.PluginOutcome
			var receipt apppb.ConfiguredPlugin
			if err != nil || proto.Unmarshal(b, &saved) != nil || saved.Method != pluginConfigure || saved.Status != "accepted" || proto.Unmarshal(saved.Result, &receipt) != nil || receipt.Conflict != r.out.Conflict || receipt.Revision != winner.out.Revision || receipt.Current != nil {
				t.Fatalf("receipt %v: %v %v", q, err, &saved)
			}
		}
	}
	if replay := configApply(t, f, winner.op, m, false); !proto.Equal(winner.out, replay) {
		t.Fatal("different replay result")
	}
	if got := configInfo(t, f, autocompact.ID, "").Config.Revision; got != winner.out.Revision {
		t.Fatal("replay advanced revision")
	}
	id := localCommandID(WithOp(f.ctx, winner.op))
	for _, q := range []*apppb.ReadPluginOp{{CommandId: id[:], Op: winner.op}, {CommandId: id[:15]}, {CommandId: id[:], Principal: "other"}} {
		if _, err := f.app.pluginOp(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(q)); err == nil {
			t.Fatal("ambiguous native lookup")
		}
	}
	if _, err := f.app.pluginOp(f.ctx, peerOf(7, keywire.RoleMember), mustMarshal(&apppb.ReadPluginOp{CommandId: id[:]})); err == nil {
		t.Fatal("receipt crossed devices")
	}
}

func TestPluginConfigAccess(t *testing.T) {
	f, _ := idleFixture(t)
	_, other := f.tempProject()
	scope := &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: f.app.sessionURI(sid)}}
	admin, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	read, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	control, tok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, scope, time.Hour)
	ordinary, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	node := configInfo(t, f, autocompact.ID, "")
	session := configInfo(t, f, autocompact.ID, sid)
	otherView := configInfo(t, f, autocompact.ID, other)
	call := func(token, method, op string, m proto.Message, want int) map[string]any {
		t.Helper()
		b, err := protojson.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		code, out := f.api(loopback, token, method, string(b), "Idempotency-Key", op)
		if code != want {
			t.Fatalf("%s %s: %d %v, want %d", method, op, code, out, want)
		}
		return out
	}
	for _, method := range []string{pluginListQuery, pluginInfoQuery, pluginConfigure, pluginOpQuery} {
		kind := state.KindQuery
		if method == pluginConfigure {
			kind = state.KindCommand
		}
		if err := f.app.Authorize(f.ctx, state.AuthRequest{Kind: kind, Peer: keywire.Peer{Role: keywire.RoleGuest}, Name: method}); err == nil {
			t.Fatalf("guest reached %s", method)
		}
	}
	nodeRead := &apppb.ReadPlugin{Instance: autocompact.ID}
	out := call(read, pluginInfoQuery, "read", nodeRead, 200)
	if s := pluginJSON(out); !strings.Contains(s, "reason") || strings.Contains(s, `"editable":true`) {
		t.Fatal("read access reported writable", s)
	}
	call(control, pluginInfoQuery, "forbidden", nodeRead, 403)
	call(control, pluginListQuery, "whole", &apppb.ListPlugins{}, 403)
	call(control, pluginListQuery, "cross", &apppb.ListPlugins{Scope: "session", SessionId: other}, 403)
	call(control, pluginInfoQuery, "cross", &apppb.ReadPlugin{Instance: autocompact.ID, Scope: "session", SessionId: other}, 403)
	missingRefusal := call(control, pluginInfoQuery, "missing", &apppb.ReadPlugin{Instance: "not-installed", Scope: "session", SessionId: sid}, 403)
	noConfigRefusal := call(control, pluginInfoQuery, "noconfig", &apppb.ReadPlugin{Instance: "sticky", Scope: "session", SessionId: sid}, 403)
	if pluginJSON(missingRefusal) != pluginJSON(noConfigRefusal) {
		t.Fatalf("narrow token distinguished missing vs unconfigurable plugin: %v vs %v", missingRefusal, noConfigRefusal)
	}
	out = call(control, pluginInfoQuery, "allowed", &apppb.ReadPlugin{Instance: autocompact.ID, Scope: "session", SessionId: sid}, 200)
	if out["config"] == nil || out["grants"] != nil || out["fresh"] != nil || !strings.Contains(pluginJSON(out), `"editable":true`) {
		t.Fatal(out)
	}
	list := call(control, pluginListQuery, "list", &apppb.ListPlugins{Scope: "session", SessionId: sid}, 200)
	if s := pluginJSON(list); strings.Contains(s, "sticky") || strings.Contains(s, "schemaJson") || !strings.Contains(s, autocompact.ID) {
		t.Fatal(s)
	}
	for _, token := range []string{read, ordinary, control} {
		call(token, pluginConfigure, "denied", configEdit(node, `{"compactThreshold":0}`), 403)
	}
	call(control, pluginConfigure, "cross", configEdit(otherView, `{"compactThreshold":0}`), 403)
	call(read, pluginConfigure, "session", configEdit(session, `{"compactThreshold":0}`), 403)
	edit := configEdit(session, `{"compactThreshold":0}`)
	accepted := call(control, pluginConfigure, "allowed", edit, 200)
	if accepted["revision"] == nil || accepted["conflict"] != nil {
		t.Fatal(accepted)
	}
	if o := call(control, pluginOpQuery, "receipt", &apppb.ReadPluginOp{Op: "allowed"}, 200); o["method"] != pluginConfigure || o["result"] == nil {
		t.Fatal(o)
	}
	call(read, pluginOpQuery, "private", &apppb.ReadPluginOp{Op: "allowed"}, 404)
	if o := call(control, pluginConfigure, "allowed", edit, 200); o["revision"] != accepted["revision"] {
		t.Fatal("HTTP replay")
	}
	call(admin, pluginConfigure, "manage", configEdit(node, `{"compactThreshold":33000}`), 200)
	if f.session(other).CompactThreshold != nil || f.session(sid).CompactThreshold == nil {
		t.Fatal("wrong session")
	}
	// Bypass the HTTP preflight to exercise the transaction's own check.
	ctx := withToken(f.ctx, tok)
	peer := keywire.Peer{Key: tokenPeerKey(tok.Id)}
	checkDenied := func(ctx context.Context, m *apppb.ConfigurePlugin) {
		t.Helper()
		err := f.srv.Update(ctx, func(tx state.Tx) error {
			return f.app.configurePlugin(ctx, state.Call{Tx: tx, Peer: peer, Payload: mustMarshal(m)})
		})
		if rejected(err) != "forbidden" {
			t.Fatalf("in-transaction check: %v", err)
		}
	}
	checkDenied(ctx, configEdit(configInfo(t, f, autocompact.ID, other), `{"compactThreshold":12}`))
	f.must("token.revoke", &apppb.RevokeToken{Id: tok.Id})
	checkDenied(ctx, configEdit(configInfo(t, f, autocompact.ID, sid), `{"compactThreshold":12}`))
}

func TestPluginConfigMixedVersions(t *testing.T) {
	f, _ := idleFixture(t)
	d := configInfo(t, f, autocompact.ID, "")
	// Build a reader with the pre-configuration field set. Round-trip
	// both responses while discarding fields the old reader cannot know.
	file := protodesc.ToFileDescriptorProto(apppb.File_vandra_app_v1_plugin_proto)
	for _, m := range file.MessageType {
		switch m.GetName() {
		case "PluginInstance":
			m.Field = m.Field[:10] // Before config and presentation metadata.
		case "PluginDetail":
			m.Field = m.Field[:len(m.Field)-1]
		}
	}
	desc, err := protodesc.NewFile(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := func(b []byte, dst proto.Message) {
		t.Helper()
		old := dynamicpb.NewMessage(desc.Messages().ByName(dst.ProtoReflect().Descriptor().Name()))
		if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, old); err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(mustMarshal(old), dst); err != nil {
			t.Fatal(err)
		}
	}
	var old apppb.PluginDetail
	legacy(mustMarshal(d), &old)
	if old.Config != nil || old.Plugin.Config != nil || old.Plugin.Name != d.Plugin.Name || old.Plugin.Generation != d.Plugin.Generation || old.Plugin.Enabled != d.Plugin.Enabled {
		t.Fatal(&old)
	}
	b, err := f.app.listPlugins(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var list apppb.ListedPlugins
	legacy(b, &list)
	if len(list.Plugins) == 0 || !bytes.Contains(mustMarshal(&list), []byte("sticky")) {
		t.Fatal("legacy list lost plugins")
	}
	for i, change := range []func(*apppb.ConfigurePlugin){
		func(m *apppb.ConfigurePlugin) { m.SchemaRevision = "old" },
		func(m *apppb.ConfigurePlugin) { m.Generation = "old" },
	} {
		m := configEdit(d, `{"compactThreshold":0}`)
		change(m)
		out := configApply(t, f, fmt.Sprintf("conflict%d", i), m, true)
		if !proto.Equal(out.Current, d.Config) {
			t.Fatal("wrong current settings")
		}
	}
	for i, change := range []func(*apppb.ConfigurePlugin){
		func(m *apppb.ConfigurePlugin) { m.Scope = "network" },
		func(m *apppb.ConfigurePlugin) { m.Scope = "project" },
		func(m *apppb.ConfigurePlugin) { m.Scope = "" },
		func(m *apppb.ConfigurePlugin) { m.ExpectedRevision = "" },
		func(m *apppb.ConfigurePlugin) { m.SchemaRevision = "" },
		func(m *apppb.ConfigurePlugin) { m.SessionId = sid },
		func(m *apppb.ConfigurePlugin) { m.ProtoReflect().SetUnknown([]byte{0x78, 1}) },
		func(m *apppb.ConfigurePlugin) { m.Set = []byte(`{"compactThreshold":1000001,"compactPriority":false}`) },
	} {
		m := configEdit(d, `{"compactThreshold":0}`)
		change(m)
		if _, err := configCall(f, fmt.Sprintf("bad%d", i), m); err == nil {
			t.Fatal(i)
		}
	}
	m := configEdit(configInfo(t, f, autocompact.ID, sid), `{"compactThreshold":0}`)
	m.ParentRevision = ""
	if _, err := configCall(f, "no-parent", m); err == nil {
		t.Fatal("missing parent revision")
	}
	if !proto.Equal(configInfo(t, f, autocompact.ID, ""), d) {
		t.Fatal("invalid edits wrote settings")
	}
}

func TestPluginConfigUnsupportedSession(t *testing.T) {
	f, _ := newCompactFixture(t)
	loadedPlugins(t, f)
	d := configInfo(t, f, autocompact.ID, sid)
	if v := configField(t, d.Config, "compactThreshold"); v.Editable || v.Reason == "" {
		t.Fatal(v)
	}
	if _, err := configCall(f, "unsupported", configEdit(d, `{"compactThreshold":0,"compactPriority":false}`)); err == nil {
		t.Fatal("unsupported threshold")
	}
	if s := f.session(sid); s.CompactThreshold != nil || s.CompactPriority != "" {
		t.Fatal("partial change")
	}
}

func TestPluginConfigThresholdSeparateFromWindow(t *testing.T) {
	f, _ := idleFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.CompactWindow = 200_000
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	configApply(t, f, "node-line", configEdit(configInfo(t, f, autocompact.ID, ""), `{"compactThreshold":240000}`), false)
	d := configInfo(t, f, autocompact.ID, sid)
	if v := configField(t, d.Config, "compactThreshold"); v.LocalJson != nil || string(v.EffectiveJson) != "240000" || v.Source != "node" {
		t.Fatalf("configured line changed by window: %v", v)
	}
	b, err := f.srv.Call(f.ctx, keywire.Peer{Role: keywire.RoleMember}, state.KindCommand, [16]byte{}, "session.compactPolicy", mustMarshal(&apppb.GetCompactPolicy{SessionId: sid}))
	var status apppb.CompactStatus
	if err != nil || proto.Unmarshal(b, &status) != nil {
		t.Fatalf("compact policy query: %v", err)
	}
	if status.GetCompactThreshold() != 240_000 || status.GetEffectiveThreshold() != 240_000 {
		t.Fatalf("policy threshold=%d effective=%d", status.GetCompactThreshold(), status.GetEffectiveThreshold())
	}
	configApply(t, f, "session-line", configEdit(d, `{"compactThreshold":180000}`), false)
	if s := f.session(sid); s.CompactWindow != 200_000 || s.GetCompactThreshold() != 180_000 {
		t.Fatalf("window=%d threshold=%d", s.CompactWindow, s.GetCompactThreshold())
	}
	configApply(t, f, "session-clear", configEdit(configInfo(t, f, autocompact.ID, sid), "", "compactThreshold"), false)
	if s := f.session(sid); s.CompactWindow != 200_000 || s.CompactThreshold != nil {
		t.Fatalf("window=%d threshold=%v", s.CompactWindow, s.CompactThreshold)
	}
}

func TestPluginConfigLegacyLastWriteWinsConflictsStaleConfigure(t *testing.T) {
	f, _ := idleFixture(t)
	// Node scope: new client saves 240k, legacy node.compactPolicy overwrites to 180k
	// (last-write-wins), and a stale plugin.configure with the 240k revision must conflict.
	configApply(t, f, "node-new", configEdit(configInfo(t, f, autocompact.ID, ""), `{"compactThreshold":240000}`), false)
	staleNode := configInfo(t, f, autocompact.ID, "")
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(180000)})
	nodeConflict := configApply(t, f, "node-stale", configEdit(staleNode, `{"compactThreshold":210000}`), true)
	if string(configField(t, nodeConflict.Current, "compactThreshold").LocalJson) != "180000" {
		t.Fatalf("node conflict current: %v", nodeConflict.Current)
	}

	// Session scope: new client saves 160k, legacy session.update overwrites to 120k,
	// and a stale plugin.configure with the 160k revision must conflict.
	configApply(t, f, "sess-new", configEdit(configInfo(t, f, autocompact.ID, sid), `{"compactThreshold":160000}`), false)
	staleSess := configInfo(t, f, autocompact.ID, sid)
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: proto.Int32(120000)})
	sessConflict := configApply(t, f, "sess-stale", configEdit(staleSess, `{"compactThreshold":150000}`), true)
	if string(configField(t, sessConflict.Current, "compactThreshold").LocalJson) != "120000" {
		t.Fatalf("session conflict current: %v", sessConflict.Current)
	}
	if s := f.session(sid); s.GetCompactThreshold() != 120_000 {
		t.Fatalf("stale configure overwrote legacy write: %d", s.GetCompactThreshold())
	}
}
