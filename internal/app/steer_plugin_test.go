package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/agentplugin"
)

func TestSilentSteeringPausesNode(t *testing.T) {
	const child = "VANDRA_TEST_SILENT_STEERING"
	if os.Getenv(child) == "1" {
		os.Exit(silentSteering())
	}
	p, err := agentplugin.Start(t.Context(), "test", []string{os.Args[0], "-test.run=^TestSilentSteeringPausesNode$"}, agentplugin.Init{
		Dir: t.TempDir(), ExtraEnv: []string{child + "=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	app.CheckSilentSteering(t, p)
}

func silentSteering() int {
	dec := json.NewDecoder(os.Stdin)
	var turn, steer int64
	cancelled := make(map[int64]bool)
	for {
		var req struct {
			ID     int64
			Method string
			Params struct {
				ID int64 `json:"id,string"`
			}
		}
		if dec.Decode(&req) != nil {
			return 0
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"protocol":%d}}`+"\n", req.ID, agentplugin.Protocol)
		case "turn":
			if turn == 0 {
				turn = req.ID
				continue
			}
			if !cancelled[turn] || !cancelled[steer] {
				return 1
			}
			for _, id := range []int64{steer, turn, req.ID} {
				fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", id)
			}
		case "steer":
			if steer != 0 {
				return 1
			}
			steer = req.ID
		case "$/cancel":
			cancelled[req.Params.ID] = true
		default:
			return 1
		}
	}
}
