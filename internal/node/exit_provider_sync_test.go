package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestHostedExitRemovesCopiedProviderSecretsWhileStopped(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(secret, []byte("synthetic-key"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &hostedExit{dir: dir}
	p := []app.ExitProvider{{Agent: "claude", Provider: app.Provider{ID: "synthetic", SecretFile: secret}}}
	if err := h.SyncProviders(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dir, "keys", "claude-synthetic")
	if _, err := os.Stat(copied); err != nil {
		t.Fatal(err)
	}
	if err := h.SyncProviders(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Fatalf("obsolete secret retained: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var retained []app.ExitProvider
	if err := json.Unmarshal(data, &retained); err != nil || len(retained) != 0 {
		t.Fatalf("restart would restore providers: %s %v", data, err)
	}
}
