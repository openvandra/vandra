package claude

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type legacyRequest struct {
	grant, group, account, settings, model, provider string
	now                                              time.Time
}

func verifyLegacyEvidence(blob *apppb.BridgeNative, key []byte, oldRoot string, epoch time.Time, q legacyRequest) (*keptRun, string) {
	if blob == nil || blob.Size == 0 || blob.Size > maxNative || len(blob.Binding) > 1<<20 || len(key) != 32 {
		return nil, "size"
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(blob.Binding)
	if !hmac.Equal(mac.Sum(nil), blob.Mac) {
		return nil, "mac"
	}
	var b nativeBinding
	sum := sha256.Sum256(key)
	switch {
	case json.Unmarshal(blob.Binding, &b) != nil || b.Ver != 0 || b.Agent != "claude" || !validKeptID(b.ID) || b.State.Digest == "" || !checkpointStop(b.Stop, b.State.Pending):
		return nil, "binding"
	case q.grant == "" || q.account == "" || b.GrantID != q.grant || b.Group != q.group || b.Account != q.account || b.Settings != q.settings || b.Model != q.model || b.Provider != q.provider:
		return nil, "scope"
	case q.now.Before(epoch) || q.now.After(epoch.Add(keptTTL)) || b.Used.After(epoch) || b.Used.After(q.now.Add(time.Minute)) || q.now.Sub(b.Used) > keptTTL:
		return nil, "ttl"
	case b.KeyID != hex.EncodeToString(sum[:]) || b.Work != filepath.Join(oldRoot, "kept", b.ID, "work"):
		return nil, "authority"
	}
	return &keptRun{ID: b.ID, Group: b.Group, GrantID: b.GrantID, Settings: b.Settings, Account: b.Account, Provider: b.Provider, Model: b.Model, State: b.State, Used: b.Used, Ready: true, digest: b.Digest, origin: "legacy"}, "ok"
}

func legacyPrefix(root *os.Root, m *legacyManifest, k *keptRun, blob *apppb.BridgeNative) []byte {
	name := "project/" + k.ID + ".jsonl"
	var entry *legacyEntry
	for i := range m.Entries {
		if m.Entries[i].Path == name {
			entry = &m.Entries[i]
			break
		}
	}
	if entry == nil || entry.Type != "file" || entry.Size < int64(blob.Size) {
		return nil
	}
	f, err := legacyFile(root, legacyBase+"/"+k.ID+"/src/"+name)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	r := io.TeeReader(io.LimitReader(f, entry.Size+1), h)
	prefix := make([]byte, blob.Size)
	if _, err := io.ReadFull(r, prefix); err != nil {
		return nil
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil || n+int64(blob.Size) != entry.Size || !bytes.Equal(h.Sum(nil), entry.Digest[:]) || sha256.Sum256(prefix) != k.digest || len(blob.Data) != 0 && !bytes.Equal(blob.Data, prefix) {
		clear(prefix)
		return nil
	}
	return prefix
}

func (a *Agent) claimLegacy(blob *apppb.BridgeNative, q legacyRequest) *keptRun {
	dir := filepath.Dir(filepath.Dir(a.Vault))
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	epoch, err := readEpoch(root, q.now)
	if err != nil || q.now.After(epoch.Add(keptTTL)) {
		return nil
	}
	b, err := legacyRead(root, legacyKey, 4096)
	if err != nil {
		return nil
	}
	defer clear(b)
	var old nativeAuthority
	if json.Unmarshal(b, &old) != nil {
		return nil
	}
	defer clear(old.Key)
	// As v0.2.89 recorded it: --dir as given, never resolved.
	oldRoot := filepath.Join(dir, legacyEngine)
	k, _ := verifyLegacyEvidence(blob, old.Key, oldRoot, epoch, q)
	if k == nil || !slices.Contains(a.LegacyIDs, k.ID) || a.engineSessions[k.ID] || a.kept[k.ID] != nil {
		return nil
	}
	raw, err := legacyRead(root, legacyBase+"/"+k.ID+"/manifest.json", maxManifest)
	var m legacyManifest
	if err != nil || json.Unmarshal(raw, &m) != nil || m.ID != k.ID || m.OldRoot != oldRoot || m.Snap != m.digest() {
		return nil
	}
	k.data = legacyPrefix(root, &m, k, blob)
	if k.data == nil {
		return nil
	}
	return k
}
