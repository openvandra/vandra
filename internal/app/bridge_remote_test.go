package app

import (
	"context"
	"io"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

type disconnectedBridge struct{}

func (disconnectedBridge) OpenExtensionStream(context.Context, byte, ...keywire.StreamOption) (*keywire.Stream, error) {
	return nil, io.EOF
}

func TestBridgeConnectionFailureAfterClientCreationIsRetryable(t *testing.T) {
	one, _, nodes, other := bridgeNodes(t)
	id, key := bridgeTo(t, one, other.self, "gate", "")
	client, err := state.NewClient(disconnectedBridge{}, state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	nodes.mu.Lock()
	nodes.client = client
	nodes.mu.Unlock()
	status, body := one.ask(id, key, "hello")
	if status != 529 || !strings.Contains(body, "cannot be reached") {
		t.Fatalf("connection failed after making the client: %d %s", status, body)
	}
}
