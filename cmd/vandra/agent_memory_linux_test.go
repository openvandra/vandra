package main

import (
	"slices"
	"testing"
)

func TestAgentMemoryIsOptInAndLeavesOtherHoldersAlone(t *testing.T) {
	t.Setenv("VANDRA_AGENT_MEMORY_MIB", "")
	regular, err := holder()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	_, plain, err := acpHolds(dir)
	if err != nil || !slices.Equal(plain, regular) {
		t.Fatalf("default holder: %q, %v", plain, err)
	}
	for _, bad := range []string{"0", "1", "-10", "1G", "256 --user", "18446744073709551615"} {
		t.Setenv("VANDRA_AGENT_MEMORY_MIB", bad)
		if _, _, err := acpHolds(dir); err == nil {
			t.Fatalf("accepted invalid memory limit %q", bad)
		}
	}
	other, err := holder()
	if err != nil || !slices.Equal(other, regular) {
		t.Fatalf("non-agent holder changed: %q, %v", other, err)
	}
}

func TestMemoryScopePreservesParentLimit(t *testing.T) {
	if sameMemoryParent("system.slice", "user.slice/app.slice") == nil || sameMemoryParent("user.slice/app.slice", "user.slice/app.slice") != nil {
		t.Fatal("unexpected scope placement")
	}
}
