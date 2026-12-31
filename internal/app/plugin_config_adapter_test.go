package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A synthetic shipped plugin. Only its manifest and Node adapter know
// the field names, the store or the authorized provider/model catalog.
const sampleManifest = `{
	"manifest":1,"id":"sample","name":"Sample","version":"1.0.0","vandra":">=0.0.0",
	"driver":"inproc/1","start":"eager","placement":"every","contributes":{"notice_policy":{}},
	"config":{"type":"object","x-ui":{"version":1,"groups":[{"id":"output","title":"Output","advanced":true}]},
	"required":["mode"],"properties":{
		"mode":{"type":"string","title":"Mode","enum":["brief","full"],"maxLength":8,"x-ui":{"scopes":["session"]}},
		"note":{"type":"string","title":"Note","maxLength":8,"x-ui":{"group":"output","scopes":["session"],"visibleWhen":{"field":"mode","equals":"full"}}},
		"account":{"type":"string","title":"Account","maxLength":32,"x-ui":{"scopes":["session"],"control":"provider"}},
		"engine":{"type":"string","title":"Engine","maxLength":32,"x-ui":{"scopes":["session"],"control":"model","provider":"account"}},
		"password":{"type":"string","title":"Password","maxLength":32,"secret":true,"x-ui":{"scopes":["session"]}},
		"path":{"type":"string","title":"Folder","maxLength":128,"x-ui":{"scopes":["node"]}}
	}}
}`

func seedConfig(t testing.TB, p *plugins, id string, c configAdapter) {
	t.Helper()
	in := plugin.Instance{ID: id, Generation: plugin.NewGeneration()}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.reg.Commit(context.Background(), registrar.Command{Kind: registrar.KindInstance, Key: registrar.InstancePrefix + id, Value: raw, Instance: id, Generation: in.Generation.String()})
	if err != nil {
		t.Fatal(err)
	}
	p.config[id] = c
}

func TestPluginConfigSample(t *testing.T) {
	f, _ := idleFixture(t)
	p := loadedPlugins(t, f)
	m, err := plugin.ParseManifest([]byte(sampleManifest), true)
	if err != nil {
		t.Fatal(err)
	}
	secretSet := false
	read := func(tx state.Tx, s *apppb.Session) (configValues, error) {
		data, ok, err := tx.Get("sample", s.GetId())
		v := configValues{values: map[string]any{}, secrets: map[string]bool{"password": secretSet}}
		if ok && err == nil {
			err = json.Unmarshal(data, &v.values)
		}
		return v, err
	}
	seedConfig(t, p, m.ID, configAdapter{
		schema: m.Settings, read: read,
		reference: func(_ state.Tx, target configTarget, provider, model string) bool {
			return target.session.GetId() == sid && (provider == "north" && (model == "" || model == "one") || provider == "south" && (model == "" || model == "two"))
		},
		write: func(tx state.Tx, target configTarget, patch map[string]any) error {
			v, err := read(tx, target.session)
			if err != nil {
				return err
			}
			for k, val := range patch {
				if val == nil {
					delete(v.values, k)
				} else {
					v.values[k] = val
				}
			}
			if err := tx.Put("sample", target.session.Id, configScalar(v.values)); err != nil {
				return err
			}
			return touchConfig(tx, m.ID, target.session.Id)
		},
	})
	info := func() *apppb.PluginDetail { return configInfo(t, f, m.ID, sid) }
	d := info()
	if bytes.Contains(d.Config.SchemaJson, []byte("path")) || configField(t, d.Config, "note").Visible {
		t.Fatal("scope or condition ignored")
	}
	secret := configField(t, d.Config, "password")
	if secret.GetSecretSet() || secret.Editable || secret.Reason != "This setting cannot be changed here yet." || secret.Source != "" || secret.LocalJson != nil || secret.EffectiveJson != nil || secret.RestoreJson != nil {
		t.Fatal(secret)
	}
	// Saving normal settings works even when an optional secret is not set.
	configApply(t, f, "sample", configEdit(d, `{"mode":"full","note":"text","account":"north","engine":"one"}`), false)
	secretSet = true
	d = info()
	if !configField(t, d.Config, "password").GetSecretSet() || !configField(t, d.Config, "note").Visible || string(configField(t, d.Config, "engine").EffectiveJson) != `"one"` {
		t.Fatal("sample settings missing")
	}
	for i, secretEdit := range []*apppb.ConfigurePlugin{
		configEdit(d, `{"password":"text"}`),
		configEdit(d, "", "password"),
	} {
		if _, err := configCall(f, fmt.Sprintf("secret-edit-%d", i), secretEdit); err == nil || !strings.Contains(err.Error(), "cannot be changed here yet") {
			t.Fatalf("secret edit %d error: %v", i, err)
		}
	}
	for i, bad := range []*apppb.ConfigurePlugin{
		configEdit(d, `{"account":"south"}`), configEdit(d, `{"engine":"two"}`),
		configEdit(d, `{"account":"private"}`, "engine"), configEdit(d, "", "account"),
		configEdit(d, "", "mode"),
		configEdit(d, `{"mode":"brief","note":"new"}`), configEdit(d, `{"mode":"brief"}`, "note"),
		configEdit(d, `{"note":"123456789"}`),
		configEdit(d, `{"path":"text"}`), configEdit(d, "", "path"),
	} {
		if _, err := configCall(f, fmt.Sprintf("invalid%d", i), bad); err == nil {
			t.Fatalf("invalid edit %d accepted", i)
		}
	}
	if !proto.Equal(info(), d) {
		t.Fatal("invalid edit changed sample")
	}
	stale := configEdit(d, "", "note")
	configApply(t, f, "pair", configEdit(d, `{"account":"south","engine":"two","mode":"brief"}`), false)
	d = info()
	if v := configField(t, d.Config, "note"); v.Visible || string(v.LocalJson) != `"text"` {
		t.Fatal("hidden value lost")
	}
	if out := configApply(t, f, "stale-unset", stale, true); !proto.Equal(out.Current, d.Config) {
		t.Fatal("stale edit did not return current settings")
	}
	if _, err := configCall(f, "hidden-unset", configEdit(d, "", "note")); err == nil {
		t.Fatal("cleared a hidden setting")
	}
	if !proto.Equal(info(), d) {
		t.Fatal("rejected edit changed hidden settings")
	}
	configApply(t, f, "show-and-unset", configEdit(d, `{"mode":"full"}`, "note"), false)
	if note := configField(t, info().Config, "note"); !note.Visible || note.LocalJson != nil {
		t.Fatal("failed to clear a newly visible setting")
	}
}

func configListFixture(t testing.TB) *App {
	t.Helper()
	a := New()
	openState(a, memStore())
	m, err := plugin.ParseManifest([]byte(sampleManifest), true)
	if err != nil {
		t.Fatal(err)
	}
	reg := registrar.NewLocal()
	p := &plugins{reg: reg, grants: &plugin.Grants{Registrar: reg}, config: map[string]configAdapter{}}
	for i := range 30 {
		// No reader installed. Listing must need only compiled metadata.
		seedConfig(t, p, fmt.Sprintf("sample-%d", i), configAdapter{schema: m.Settings})
	}
	a.plugins.Store(p)
	return a
}

func TestPluginConfigListBound(t *testing.T) {
	a := configListFixture(t)
	b, err := a.listPlugins(t.Context(), keywire.Peer{Role: keywire.RoleMember}, nil)
	var out apppb.ListedPlugins
	if err != nil || proto.Unmarshal(b, &out) != nil || len(out.Plugins) != 30 || len(b) > 8192 || bytes.Contains(b, []byte("path")) {
		t.Fatalf("list: %d bytes, %v", len(b), err)
	}
	for _, p := range out.Plugins {
		if p.Config.GetFields() != 1 || proto.Size(p.Config) > 160 {
			t.Fatal(p)
		}
	}
	t.Logf("30 plugin list: %d bytes", len(b))
}

func BenchmarkPluginConfigList30(b *testing.B) {
	a := configListFixture(b)
	b.ReportAllocs()
	var data []byte
	for b.Loop() {
		var err error
		data, err = a.listPlugins(b.Context(), keywire.Peer{Role: keywire.RoleMember}, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(data)), "wire-bytes/op")
}
