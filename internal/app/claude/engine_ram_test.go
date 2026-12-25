package claude

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

const secretMarker = "SYNTHETIC_SECRET_MARKER"

// regularFiles lists the files under root, links not followed.
func regularFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestEngineKeepsNoSessionContentOutsideItsRoot(t *testing.T) {
	a := newEngine(t)
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{System: secretMarker, Items: []*apppb.BridgeItem{user(secretMarker)}}
	if got := serve(t, a, turn); got.err != nil {
		t.Fatal(got.err)
	}
	for _, pattern := range []string{".system", "project/*.jsonl"} {
		files, err := filepath.Glob(filepath.Join(a.Engine, "kept", "*", pattern))
		if err != nil || len(files) != 1 {
			t.Fatalf("missing retained %s: %v %v", pattern, files, err)
		}
		if b, err := os.ReadFile(files[0]); err != nil || !bytes.Contains(b, []byte(secretMarker)) {
			t.Fatalf("missing marker in %s: %v", pattern, err)
		}
	}
	for _, path := range regularFiles(t, a.Projects) {
		if b, err := os.ReadFile(path); err != nil || bytes.Contains(b, []byte(secretMarker)) {
			t.Fatalf("session content outside the engine root: %s", path)
		}
	}
	if err := a.Release(t.Context(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	for _, path := range regularFiles(t, a.Engine) {
		if filepath.Base(path) != "native.key" {
			t.Fatalf("a released session left %s", path)
		}
	}
}

func TestEngineSweepsWhatADeadProcessLeftAtStart(t *testing.T) {
	a := newEngine(t)
	id := newID()
	dir := filepath.Join(a.Engine, "kept", id, "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(secretMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.Engine, "kept", id)); !os.IsNotExist(err) {
		t.Fatalf("a dead process's session survived the start: %v", err)
	}
}
