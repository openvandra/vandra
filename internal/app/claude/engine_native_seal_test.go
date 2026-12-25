package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestNativeCheckpointBinding(t *testing.T) {
	a := &Agent{Engine: filepath.Join(t.TempDir(), "engine"), Projects: filepath.Join(t.TempDir(), "projects")}
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := a.nativeAccountChanged("synthetic-account"); err != nil {
		t.Fatal(err)
	}
	id := newID()
	keyID := sha256.Sum256(a.nativeKey)
	data := []byte("synthetic native record\n")
	b := nativeBinding{Ver: 2, ID: id, Group: "caller-conversation", Account: "synthetic-account", Provider: "synthetic-provider", Model: "synthetic-model", Settings: "synthetic-settings", Agent: "claude", Work: "kept/" + id + "/work", KeyID: hex.EncodeToString(keyID[:]), Stop: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, State: bridgeconv.State{Digest: "synthetic-history"}, Digest: sha256.Sum256(data), Used: time.Now()}
	binding, _ := json.Marshal(b)
	good := &apppb.BridgeNative{Data: data, Binding: binding, Mac: a.nativeMAC(binding)}
	open := func(a *Agent, s *apppb.BridgeNative, group, account, model, settings string) bool {
		k, _ := a.openNative(s, group, account, settings, model, "synthetic-provider", "")
		return k != nil
	}
	if !open(a, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("authentic checkpoint refused")
	}
	restarted := &Agent{Engine: filepath.Join(t.TempDir(), "engine"), Vault: a.Engine, Projects: a.Projects}
	if err := restarted.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	if !open(restarted, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("new RAM generation refused checkpoint")
	}
	for _, grant := range []string{"", "grant-a", "grant-b"} {
		bound := b
		bound.GrantID = grant
		copy := proto.CloneOf(good)
		copy.Binding, _ = json.Marshal(bound)
		copy.Mac = a.nativeMAC(copy.Binding)
		k, _ := a.openNative(copy, b.Group, b.Account, b.Settings, b.Model, b.Provider, "grant-a")
		if (k != nil) != (grant == "grant-a") {
			t.Fatal("grant scope lost")
		}
	}
	a.kept[id] = &keptRun{ID: id, active: true}
	if open(a, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("checkpoint was claimed concurrently")
	}
	delete(a.kept, id)
	for _, change := range []string{"data", "mac", "caller", "account", "model", "settings", "version", "expired", "path", "length"} {
		t.Run(change, func(t *testing.T) {
			s := proto.CloneOf(good)
			group, account, model, settings := b.Group, b.Account, b.Model, b.Settings
			switch change {
			case "data":
				s.Data[0] ^= 1
			case "mac":
				s.Mac[0] ^= 1
			case "caller":
				group = "another-caller"
			case "account":
				account = "another-account"
			case "model":
				model = "another-model"
			case "settings":
				settings = "another-settings"
			case "version", "expired", "path", "length":
				altered := b
				switch change {
				case "version":
					altered.Ver = 0
				case "expired":
					altered.Used = time.Now().Add(-keptTTL - time.Second)
				case "length":
					altered.Stop = apppb.BridgeStopReason_BRIDGE_STOP_REASON_LENGTH
				case "path":
					altered.Work = filepath.Join(t.TempDir(), "outside")
				}
				s.Binding, _ = json.Marshal(altered)
				s.Mac = a.nativeMAC(s.Binding)
			}
			if open(a, s, group, account, model, settings) {
				t.Fatal("mismatched checkpoint accepted")
			}
		})
	}
	other := &Agent{Engine: filepath.Join(t.TempDir(), "engine"), Projects: filepath.Join(t.TempDir(), "projects")}
	if err := other.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	if open(other, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("another engine accepted checkpoint")
	}
	if err := a.nativeAccountChanged(""); err != nil {
		t.Fatal(err)
	}
	if err := a.nativeAccountChanged("synthetic-account"); err != nil {
		t.Fatal(err)
	}
	if open(a, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("checkpoint survived an observed sign-out and sign-in")
	}
	a.Close()
	if err := os.Remove(filepath.Join(a.Engine, "native.key")); err != nil {
		t.Fatal(err)
	}
	reinstalled := &Agent{Engine: a.Engine, Projects: a.Projects}
	if err := reinstalled.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reinstalled.Close)
	if open(reinstalled, good, b.Group, b.Account, b.Model, b.Settings) {
		t.Fatal("reinstall accepted old checkpoint")
	}
}
