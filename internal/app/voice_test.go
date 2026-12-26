package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const voiceTestSecret = "synthetic-voice-secret-0123456789"

func voiceWS(token string) *apppb.SaveVoice {
	return &apppb.SaveVoice{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS, Ws: &apppb.SaveWsVoice{Urls: []string{"wss://speech.example/stream"}, Token: token}}
}

func voiceVolc(key string) *apppb.SaveVoice {
	return &apppb.SaveVoice{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC, Volc: &apppb.SaveVolcVoice{ApiKey: key}}
}

func voiceCommand(f *fixture, peer keywire.Peer, name string, m proto.Message) error {
	return asKeywire(f.app, peer, state.KindCommand, name, func() error {
		return f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.commands()[name](f.ctx, state.Call{Peer: peer, Tx: tx, Payload: mustMarshal(m)})
		})
	})
}

func mustVoice(t *testing.T, f *fixture, name string, m proto.Message) {
	t.Helper()
	if err := voiceCommand(f, member, name, m); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceSecretsStayInThePrivateFile(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.VoiceFile = filepath.Join(t.TempDir(), "voice.json") })
	mustVoice(t, f, "voice.save", voiceVolc(voiceTestSecret))
	mustVoice(t, f, "voice.save", voiceVolc(""))
	if f.app.heldVoice().Volc.ApiKey != voiceTestSecret {
		t.Fatal("empty secret lost the held key")
	}
	row := &apppb.Voice{}
	b := f.rows(voiceName)[voiceName]
	if bytes.Contains(b, []byte(voiceTestSecret)) || proto.Unmarshal(b, row) != nil || row.GetVolc().GetKeyHint() != "…6789" {
		t.Fatal("unsafe voice entity")
	}
	info, err := os.Stat(f.app.VoiceFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("voice file is not private")
	}
	mustVoice(t, f, "voice.save", voiceWS(voiceTestSecret))
	mustVoice(t, f, "voice.save", voiceWS(""))
	if f.app.heldVoice().Ws.Token != voiceTestSecret {
		t.Fatal("empty token lost the held token")
	}
	if bytes.Contains(f.rows(voiceName)[voiceName], []byte(voiceTestSecret)) {
		t.Fatal("token reached devices")
	}
	refusedAs(t, "invalid", voiceCommand(f, member, "voice.save", voiceVolc("")))
	clear := voiceWS("")
	clear.Ws.ClearToken = true
	mustVoice(t, f, "voice.save", clear)
	if f.app.heldVoice().Ws.Token != "" {
		t.Fatal("clear_token kept token")
	}
	for _, peer := range []keywire.Peer{{Role: keywire.RoleGuest}, {Role: keywire.RoleOwner}} {
		refusedAs(t, "forbidden", voiceCommand(f, peer, "voice.save", voiceWS("")))
		refusedAs(t, "forbidden", voiceCommand(f, peer, "voice.remove", &apppb.RemoveVoice{}))
	}
	mustVoice(t, f, "voice.remove", &apppb.RemoveVoice{})
	if len(f.rows(voiceName)) != 0 || !f.app.heldVoice().Removed {
		t.Fatal("removal not published")
	}
	disk, err := os.ReadFile(f.app.VoiceFile)
	if err != nil || bytes.Contains(disk, []byte(voiceTestSecret)) {
		t.Fatal("removed secret remains")
	}
}

func TestVoiceSyncKeepsTheNewerSettingAndRemoval(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.VoiceFile = filepath.Join(t.TempDir(), "voice.json") })
	mustVoice(t, two, "voice.save", voiceWS(voiceTestSecret))
	one.eventually("voice reaches peer", func() bool { return one.app.heldVoice().live() })
	older := one.app.heldVoice()
	mustVoice(t, one, "voice.remove", &apppb.RemoveVoice{})
	two.eventually("removal reaches peer", func() bool { return two.app.heldVoice().Removed })
	one.app.pullAllVoice(one.ctx)
	two.app.pullAllVoice(two.ctx)
	// A live copy at the same timestamp also loses to removal.
	older.ChangedMs = one.app.heldVoice().ChangedMs
	if err := one.app.takeVoice(one.ctx, older); err != nil {
		t.Fatal(err)
	}
	if one.app.heldVoice().live() || len(one.rows(voiceName)) != 0 {
		t.Fatal("removed setting returned")
	}
	for _, peer := range outsiders() {
		for _, src := range []state.QuerySource{voiceSharer{two.app}, voiceTold{two.app}} {
			var b []byte
			err := asKeywire(two.app, peer, state.KindQuery, sharedVoiceQuery, func() (err error) { b, err = src.Query(two.ctx, peer, nil); return err })
			refusedAs(t, "forbidden", err)
			if bytes.Contains(b, []byte(voiceTestSecret)) {
				t.Fatal("secret reached outsider")
			}
		}
	}
}

// A list that passes each address's check but not the file's size would
// be written and then never read back, turning dictation off.
func TestVoiceRefusesAddressesTooLongToKeep(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.VoiceFile = filepath.Join(t.TempDir(), "voice.json") })
	mustVoice(t, f, "voice.save", voiceWS(voiceTestSecret))
	long := voiceWS("")
	long.Ws.Urls = nil
	for i := range 40 {
		long.Ws.Urls = append(long.Ws.Urls, fmt.Sprintf("wss://speech.example/%d/%s", i, strings.Repeat("a", 1990)))
	}
	refusedAs(t, "invalid", voiceCommand(f, member, "voice.save", long))
	// Within the limit until the save stamps its time, one byte over after.
	stamp := len(`,"changed_ms":`) + len(fmt.Sprint(time.Now().UnixMilli()))
	target := maxVoiceFile - stamp + 1
	near := voiceWS("")
	near.Ws.Urls = nil
	for {
		// As saving will merge it: the held token kept.
		b := mustJSON(t, voiceSetting{Kind: near.Kind, Ws: &apppb.SaveWsVoice{Urls: near.Ws.Urls, Token: voiceTestSecret}})
		if len(b) >= target {
			last := len(near.Ws.Urls) - 1
			near.Ws.Urls[last] = near.Ws.Urls[last][:len(near.Ws.Urls[last])-(len(b)-target)]
			break
		}
		near.Ws.Urls = append(near.Ws.Urls, fmt.Sprintf("wss://speech.example/%d/%s", len(near.Ws.Urls), strings.Repeat("a", 1990)))
	}
	if c, _ := mergeVoice(near, f.app.heldVoice()); len(mustJSON(t, c)) != target {
		t.Fatal("near-limit setting not built")
	}
	refusedAs(t, "invalid", voiceCommand(f, member, "voice.save", near))
	if held := f.app.heldVoice(); !held.live() || len(held.Ws.Urls) != 1 || held.Ws.Token != voiceTestSecret {
		t.Fatal("the setting held was lost")
	}
}

func TestVoiceRejectsMalformedSettings(t *testing.T) {
	now := time.Now()
	for _, c := range []voiceSetting{
		{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS, Ws: &apppb.SaveWsVoice{Urls: []string{"https://speech.example"}}},
		{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS, Ws: &apppb.SaveWsVoice{Urls: []string{"wss://a.example", "wss://a.example"}}},
		{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS, Ws: &apppb.SaveWsVoice{}},
		{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC, Volc: &apppb.SaveVolcVoice{ApiKey: voiceTestSecret, AppKey: "app", AccessKey: "key"}},
		{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC, Volc: &apppb.SaveVolcVoice{AppKey: "app"}},
		{Removed: true, Ws: &apppb.SaveWsVoice{Token: voiceTestSecret}},
		{Removed: true, ChangedMs: now.Add(maxRelaySkew + time.Minute).UnixMilli()},
	} {
		_, _, err := readSharedVoice(mustMarshal(c.shared()), now)
		refusedAs(t, "invalid", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
