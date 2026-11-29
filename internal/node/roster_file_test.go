package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRosterFileSizeBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roster.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxRosterFile+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIdentity(dir); err == nil || !strings.Contains(err.Error(), "roster file is too large") {
		t.Fatalf("oversized roster: %v", err)
	}
}

func TestFirstStartDropsInterruptedRoster(t *testing.T) {
	dir := t.TempDir()
	first, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "identity.json")); err != nil {
		t.Fatal(err)
	}
	fresh, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Network == fresh.Network || len(fresh.Roster.Records()) != 2 {
		t.Fatal("interrupted first start did not create fresh network")
	}
	if _, _, ok := fresh.Roster.Admit(first.Keypair.Public); ok {
		t.Fatal("other network's records survived")
	}
}
