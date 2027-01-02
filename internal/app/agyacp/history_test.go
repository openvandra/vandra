package agyacp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/openvandra/vandra/internal/app/acpagent"
)

func TestImportHistoryKeepsAccountOwnership(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "agy")
	const native = "11111111-1111-1111-1111-111111111111"
	data := "#!/bin/sh\nprintf 'ID SIZE MODIFIED STATUS TITLE\\n" + native + " 1.0 MB 2026-12-01 14:30 idle External\\n'\n"
	if err := os.WriteFile(path, []byte(data), 0700); err != nil {
		t.Fatal(err)
	}
	a := &Agent{dir: dir, cfg: Config{Path: path, Dir: dir, Env: []string{"PATH=/usr/bin:/bin"}}}
	if !a.canImportHistory(t.Context(), native, "") {
		t.Fatal("default native history refused")
	}
	for _, tc := range []struct{ native, account string }{{native, "other-account"}, {"unknown", ""}, {"../escape", ""}} {
		if a.canImportHistory(t.Context(), tc.native, tc.account) {
			t.Fatalf("accepted %v", tc)
		}
	}
	transfer := filepath.Join(dir, "transfers", native+".json")
	if err := os.MkdirAll(filepath.Dir(transfer), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transfer, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.canImportHistory(t.Context(), native, "") {
		t.Fatal("imported transferred session")
	}
	if err := os.Remove(transfer); err != nil {
		t.Fatal(err)
	}
	recording := acpagent.SavedTranscript(dir, native).Path
	if err := os.MkdirAll(filepath.Dir(recording), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recording, []byte(`{"account":"another-account"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.canImportHistory(t.Context(), native, "") {
		t.Fatal("imported another account's recording")
	}
}
