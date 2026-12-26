package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// v0.2.89 recorded work under --dir as given: a link in it, or a relative
// --dir, must not keep its sessions from being claimed.
func TestLegacyIsolationAndClaim(t *testing.T) {
	t.Run("plain", func(t *testing.T) { legacyClaim(t, t.TempDir()) })
	t.Run("through a link", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "exit")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		legacyClaim(t, link)
	})
	t.Run("relative", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.Mkdir("exit", 0700); err != nil {
			t.Fatal(err)
		}
		legacyClaim(t, "exit")
	})
}

func legacyClaim(t *testing.T, dir string) {
	now := time.Now().UTC()
	id := newID()
	old := filepath.Join(dir, legacyEngine)
	path := filepath.Join(old, "kept", id)
	vault := filepath.Join(dir, "vault", "claude")
	for _, p := range []string{vault, filepath.Join(path, "project"), filepath.Join(path, "work")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key := bytes.Repeat([]byte{4}, 32)
	record, _ := json.Marshal(nativeAuthority{Key: key, Account: "account"})
	data := []byte("synthetic prefix")
	for name, b := range map[string][]byte{filepath.Join(old, "native.key"): record, filepath.Join(path, "project", id+".jsonl"): append(bytes.Clone(data), []byte("tail")...), filepath.Join(path, "work", "file"): []byte(secretMarker)} {
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	hash := sha256.Sum256(key)
	binding := nativeBinding{ID: id, Group: "group", GrantID: "grant", Agent: "claude", Account: "account", Settings: "settings", Model: "model", Provider: "provider", KeyID: hex.EncodeToString(hash[:]), Work: filepath.Join(path, "work"), Used: now, Stop: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, State: bridgeconv.State{Digest: "history"}, Digest: sha256.Sum256(data)}
	raw, _ := json.Marshal(binding)
	blob := &apppb.BridgeNative{Binding: raw, Mac: (&Agent{nativeKey: key}).nativeMAC(raw), Size: uint64(len(data))}
	q := legacyRequest{"grant", "group", "account", "settings", "model", "provider", now}
	a := &Agent{Vault: vault}
	for _, at := range []time.Time{now, now.Add(time.Minute)} {
		a.LegacyIDs = PrepareLegacy(dir, at)
		if !slices.Contains(a.LegacyIDs, id) {
			t.Fatal("missing eligible legacy source")
		}
		k := a.claimLegacy(blob, q)
		turn := &apppb.BridgeTurn{Native: blob, SealKey: bytes.Repeat([]byte{5}, 32)}
		if k == nil || !a.checkpointReady(k, turn) || k.origin != "legacy" || !bytes.Equal(k.data, data) {
			t.Fatal("wrong authenticated prefix")
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("old source still in place")
	}
	other := q
	other.grant = "another"
	if a.claimLegacy(blob, other) != nil {
		t.Fatal("cross-grant claim")
	}
	blob.Size++
	if a.claimLegacy(blob, q) != nil {
		t.Fatal("accepted unauthenticated tail")
	}
	blob.Size--
	a.engineSessions = map[string]bool{id: true}
	if a.claimLegacy(blob, q) != nil {
		t.Fatal("claimed live ID")
	}
	delete(a.engineSessions, id)
	quarantined := filepath.Join(dir, legacyBase, id)
	if err := os.WriteFile(filepath.Join(quarantined, "src", "work", "file"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(PrepareLegacy(dir, now.Add(time.Minute))) != 0 {
		t.Fatal("dirty manifest accepted")
	}
	SweepLegacy(dir, now.Add(keptTTL+time.Second))
	if _, err := os.Stat(filepath.Join(dir, legacyKey)); !os.IsNotExist(err) {
		t.Fatal("old key retained")
	}
	SweepLegacy(dir, now.Add(24*time.Hour-time.Second))
	if _, err := os.Stat(quarantined); err != nil {
		t.Fatal("premature deletion")
	}
	SweepLegacy(dir, now.Add(24*time.Hour))
	if _, err := os.Stat(quarantined); !os.IsNotExist(err) {
		t.Fatal("expired quarantine retained")
	}
}

func TestLegacyCorruptEpochAndTrash(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	trash := filepath.Join(dir, legacyBase, ".trash-"+newID())
	if err := os.MkdirAll(trash, 0700); err != nil {
		t.Fatal(err)
	}
	epoch := filepath.Join(dir, legacyEpoch)
	if err := os.WriteFile(epoch, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	PrepareLegacy(dir, now)
	if b, _ := os.ReadFile(epoch); string(b) != "corrupt" {
		t.Fatal("rewrote corrupt epoch")
	}
	if _, err := os.Stat(trash); err != nil {
		t.Fatal("deleted without epoch")
	}
	if err := os.WriteFile(epoch, epochBytes(now.Add(-24*time.Hour)), 0600); err != nil {
		t.Fatal(err)
	}
	PrepareLegacy(dir, now)
	if _, err := os.Stat(trash); !os.IsNotExist(err) {
		t.Fatal("interrupted deletion not completed")
	}
}
