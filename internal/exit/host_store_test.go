package exit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestHostStoreRejectsInvalidAndOversizedRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grants.json")
	f := grantFile{path}
	if rows, err := f.load(); err != nil || len(rows) != 0 {
		t.Fatalf("new store: %v", err)
	}
	for _, text := range []string{`null`, `{"unknown":{}}`, `{"unknown":{"Grant":{"id":"AA=="}}}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := f.load()
		if err == nil {
			t.Fatal("invalid grant loaded")
		}
	}
	if err := os.WriteFile(path, make([]byte, maxGrantFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(); err == nil {
		t.Fatal("unbounded file read")
	}
}

func TestHostStoreWritesPrivateAndKeepsPreviousFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "grants.json")
	f := grantFile{path}
	id := "00000000000000000000000000000001"
	records := map[string]*hostGrant{id: {Grant: &apppb.ExitGrant{Id: append(make([]byte, 15), 1), Label: "Synthetic", Entries: []*apppb.ExitEntry{{Agent: "synthetic"}}}, InviteKey: make([]byte, 32)}}
	if err := f.save(records); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private store: %v", err)
	}
	loaded, err := f.load()
	if err != nil || len(loaded) != 1 {
		t.Fatalf("load: %v", err)
	}
	// A directory at the destination makes replacement fail after writing.
	blocked := grantFile{filepath.Join(dir, "blocked")}
	if err := os.Mkdir(blocked.path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := blocked.save(records); err == nil {
		t.Fatal("failed replacement succeeded")
	}
	if _, err := f.load(); err != nil {
		t.Fatal("prior data lost")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "grants.json" && entry.Name() != "blocked" {
			t.Fatal("temporary grant file left behind")
		}
	}
}
