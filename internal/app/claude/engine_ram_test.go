package claude

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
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

func TestHostedEngineResumesWithoutKeepingRunFiles(t *testing.T) {
	a := newEngine(t)
	a.EngineOnly = true
	a.DiscardAfterTurn = true
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user(secretMarker)}}
	for _, want := range []string{"message 1", "message 2"} {
		got := serve(t, a, turn)
		if got.err != nil || got.text != want || got.native == nil {
			t.Fatalf("answer %q, error %v, checkpoint %t", got.text, got.err, got.native != nil)
		}
		assertHostedClean(t, a)
		turn.Native = got.native
		turn.Items = append(turn.Items, assistant(got.text), user("continue"))
	}
}

func assertHostedClean(t *testing.T, a *Agent) {
	t.Helper()
	for _, path := range regularFiles(t, a.Engine) {
		if filepath.Base(path) != "native.key" {
			t.Fatalf("hosted turn left %s", path)
		}
	}
	if entries, err := os.ReadDir(a.Projects); err != nil || len(entries) != 0 {
		t.Fatalf("project links: %v %v", entries, err)
	}
}

func TestHostedEnginePendingTool(t *testing.T) {
	a := newEngine(t)
	a.EngineOnly, a.DiscardAfterTurn = true, true
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{Conversation: "pending", Tools: echoTool, Items: []*apppb.BridgeItem{user("use the tool")}}
	first := serve(t, a, turn)
	if first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL || len(first.calls) != 1 || first.native == nil {
		t.Fatalf("pending checkpoint missing: %+v", first)
	}
	assertHostedClean(t, a)
	c := first.calls[0]
	turn.Native = first.native
	turn.Items = append(turn.Items, assistant(first.text), call(c), result(c.Id, "echoed"))
	second := serve(t, a, turn)
	data := second.native.GetData()
	if second.err != nil || second.text != "message 2" || !bytes.HasPrefix(data, first.native.Data) ||
		!bytes.Contains(data, []byte("echoed")) || !bytes.Contains(data, []byte(`"tool_use_id":"`+c.Id+`"`)) {
		t.Fatalf("missing tool continuation: %q %v", second.text, second.err)
	}
	assertHostedClean(t, a)
}

func TestHostedEngineRebuildWithoutCheckpoint(t *testing.T) {
	a := newEngine(t)
	a.EngineOnly, a.DiscardAfterTurn = true, true
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{Conversation: "history", Items: []*apppb.BridgeItem{user(secretMarker)}}
	first := serve(t, a, turn)
	if first.err != nil || first.text != "message 1" {
		t.Fatalf("first answer: %+v", first)
	}
	assertHostedClean(t, a)
	turn.Items = append(turn.Items, assistant(first.text), user("continue"))
	second := serve(t, a, turn)
	if second.err != nil || second.native == nil {
		t.Fatalf("rebuild failed: %+v", second)
	}
	for _, want := range []string{secretMarker, first.text, "continue"} {
		if !bytes.Contains(second.native.Data, []byte(want)) {
			t.Fatalf("missing history %q", want)
		}
	}
	assertHostedClean(t, a)
}
