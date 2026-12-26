//go:build codexreal && bridgereal

package codex

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealExitEphemeralStorage(t *testing.T) {
	const marker = "SYNTHETIC_EXIT_CODEX_MARKER"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", home)
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	a.EngineOnly = true
	scan := func() {
		if err := filepath.WalkDir(home, func(path string, e fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if path == a.EngineState {
				return filepath.SkipDir
			}
			if e.Type().IsRegular() {
				data, err := os.ReadFile(path)
				if os.IsNotExist(err) {
					return nil
				}
				if err != nil {
					return err
				}
				if bytes.Contains(data, []byte(marker)) {
					t.Fatal("conversation escaped the Codex engine root")
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	turn := &apppb.BridgeTurn{Conversation: "isolated", System: marker, Tools: engineEchoTools, Items: []*apppb.BridgeItem{bridgeUser("use the tool")}}
	for range 2 {
		a.EngineState = t.TempDir()
		if err := os.Chmod(a.EngineState, 0700); err != nil {
			t.Fatal(err)
		}
		if err := a.PinExitStorage(); err != nil {
			t.Fatal(err)
		}
		first := engineServe(t, a, "synthetic", turn)
		if len(first.calls) != 1 {
			t.Fatal("missing pending tool")
		}
		scan()
		c := first.calls[0]
		turn.Items = append(turn.Items, bridgeAssistant(first.text), bridgeCall(c), bridgeResult(c.Id, "echoed"))
		if got := engineServe(t, a, "synthetic", turn); got.text != "got echoed" {
			t.Fatal("missing tool result")
		}
		scan()
		a.Close()
		scan()
		a = &Agent{Command: "codex", EngineOnly: true, Home: a.Home}
		turn.Items = turn.Items[:1]
	}
}
