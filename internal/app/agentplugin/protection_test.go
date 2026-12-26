package agentplugin

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// storageAgent is an engine on Exit storage that records each turn it is
// given.
type storageAgent struct {
	testAgent
	root, vault string
	mu          sync.Mutex
	given       []string
}

func (a *storageAgent) ExitStorage() (string, string) { return a.root, a.vault }

func (a *storageAgent) Serve(_ context.Context, _ app.BridgeCaller, _ *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	a.mu.Lock()
	a.given = append(a.given, turn.GetSystem())
	a.mu.Unlock()
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{}}})
}

// Each protected turn is checked again where it runs: storage, plugin
// generation or vault changed since the attestation was taken, the turn
// is refused and its body never reaches the engine.
func TestProtectedTurnRefusedOnceStorageChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Exits keep protected storage on Linux and macOS")
	}
	for _, change := range []string{"storage fell back", "plugin restarted", "vault unusable"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			agent := &storageAgent{root: dir + "/engine", vault: dir + "/vault"}
			for _, d := range []string{agent.root, agent.vault} {
				if err := os.Mkdir(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			s := &server{agent: agent, generation: []byte("generation-0001!")}
			attest := &apppb.ExitAttestation{Level: apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED,
				PluginGen: s.generation, RootId: bridge.RootID(agent.root), VaultId: bridge.RootID(agent.vault)}
			serve := pluginPair(t, s)

			if events := serve(attest, "SYNTHETIC-FIRST"); len(events) != 1 || events[0].GetStop() == nil {
				t.Fatalf("attested turn not served: %v", events)
			}
			switch change {
			case "storage fell back":
				// What was the RAM area is now another directory, as
				// after an unmount.
				if err := os.Rename(agent.root, dir+"/unmounted"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(agent.root, 0o700); err != nil {
					t.Fatal(err)
				}
			case "plugin restarted":
				s.generation = []byte("generation-0002!")
			case "vault unusable":
				if err := os.Chmod(agent.vault, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(agent.vault, 0o700) })
			}
			events := serve(attest, "SYNTHETIC-SECOND")
			if len(events) != 1 || events[0].GetError().GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED {
				t.Fatalf("changed protection not refused: %v", events)
			}
			agent.mu.Lock()
			defer agent.mu.Unlock()
			if strings.Join(agent.given, ",") != "SYNTHETIC-FIRST" {
				t.Fatalf("engine given %q", agent.given)
			}
		})
	}
}

// pluginPair connects s to a Node side, returning a function that serves
// a turn through it and the events the Node received.
func pluginPair(t *testing.T, s *server) func(*apppb.ExitAttestation, string) []*apppb.BridgeEvent {
	toPlugin, fromNode := io.Pipe()
	toNode, fromPlugin := io.Pipe()
	var mu sync.Mutex
	var events []*apppb.BridgeEvent
	node := newConn(toNode, fromNode, func(_ context.Context, method string, params json.RawMessage) (proto.Message, error) {
		if method == "output/bridge" {
			var in apppb.PluginBridgeEvent
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			mu.Lock()
			events = append(events, in.GetEvent())
			mu.Unlock()
		}
		return nil, nil
	})
	s.c = newConn(toPlugin, fromPlugin, s.handle)
	go func() { _ = node.run() }()
	go func() { _ = s.c.run() }()
	t.Cleanup(func() {
		_ = fromNode.Close()
		_ = fromPlugin.Close()
	})
	return func(attest *apppb.ExitAttestation, body string) []*apppb.BridgeEvent {
		t.Helper()
		mu.Lock()
		events = nil
		mu.Unlock()
		if err := node.call(t.Context(), "serve", &apppb.PluginServe{Out: "o", Attest: attest, Turn: &apppb.BridgeTurn{System: body}}, nil); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return events
	}
}
