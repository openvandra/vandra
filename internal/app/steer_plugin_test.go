package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
)

func TestSilentSteeringPausesNode(t *testing.T) {
	const child = "VANDRA_TEST_SILENT_STEERING"
	if dir := os.Getenv(child); dir != "" {
		os.Exit(silentSteering(dir))
	}
	for _, mode := range []string{"blocked transcript", "user cancels first", "missing index"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			p, err := agentplugin.Start(t.Context(), "test", []string{os.Args[0], "-test.run=^TestSilentSteeringPausesNode$"}, agentplugin.Init{
				Dir: dir, ExtraEnv: []string{child + "=" + dir},
			})
			if err != nil {
				t.Fatal(err)
			}
			app.CheckSilentSteering(t, p, dir, mode)
		})
	}
}

func silentSteering(dir string) int {
	path := filepath.Join(dir, "transcript")
	dec := json.NewDecoder(os.Stdin)
	var turn, steer, lookup int64
	cancelled := make(map[string]bool)
	for {
		var req struct {
			ID     int64
			Method string
			Params struct {
				ID string
			}
		}
		if dec.Decode(&req) != nil {
			return 0
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"protocol":%d}}`+"\n", req.ID, agentplugin.Protocol)
		case "transcript":
			if steer != 0 {
				lookup = req.ID
				if err := os.WriteFile(filepath.Join(dir, "lookup"), nil, 0o600); err != nil {
					return 1
				}
				continue
			}
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"path":%q}}`+"\n", req.ID, path)
		case "stream":
			if err := os.WriteFile(filepath.Join(dir, "stream"), nil, 0o600); err != nil {
				return 1
			}
		case "turn":
			if turn == 0 {
				turn = req.ID
				if err := os.WriteFile(filepath.Join(dir, "turn"), nil, 0o600); err != nil {
					return 1
				}
				continue
			}
			if !cancelled[fmt.Sprint(turn)] || !cancelled[fmt.Sprint(steer)] {
				return 1
			}
			if lookup != 0 {
				fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"path":%q}}`+"\n", lookup, path)
			}
			for _, id := range []int64{steer, turn, req.ID} {
				fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", id)
			}
		case "steer":
			if steer != 0 {
				return 1
			}
			steer = req.ID
			if err := os.WriteFile(filepath.Join(dir, "steer"), nil, 0o600); err != nil {
				return 1
			}
		case "$/cancel":
			cancelled[req.Params.ID] = true
		default:
			return 1
		}
	}
}
