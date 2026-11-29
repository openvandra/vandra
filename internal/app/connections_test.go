package app

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSetConnectionsReplacesCollection(t *testing.T) {
	f := newFixture(t)
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	relay := "wss://relay.example"
	if err := f.app.SetConnections(f.ctx, []ConnectionInfo{{Peer: a, Path: PathDirect}, {Relay: relay}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetConnections(f.ctx, []ConnectionInfo{{Peer: b, Path: PathRelayed, Via: relay, SinceMs: 5}}); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(connectionsName)
	var got apppb.Connection
	if err := proto.Unmarshal(rows[b], &got); err != nil {
		t.Fatal(err)
	}
	want := &apppb.Connection{Peer: b, Path: apppb.ConnectionPath_CONNECTION_PATH_RELAYED, Via: relay, SinceMs: 5}
	if len(rows) != 1 || !proto.Equal(&got, want) {
		t.Fatalf("connections = %v, row = %v", rows, &got)
	}
}

func TestConnectionBoundsLeaveCollectionUnchanged(t *testing.T) {
	f := newFixture(t)
	list := make([]ConnectionInfo, maxConnections)
	for i := range list {
		list[i] = ConnectionInfo{Peer: fmt.Sprintf("%064x", i), Path: PathDirect}
	}
	if err := f.app.SetConnections(f.ctx, list); err != nil {
		t.Fatal(err)
	}
	before := f.rows(connectionsName)
	var rejection *state.Rejection
	for _, bad := range [][]ConnectionInfo{
		append(list, ConnectionInfo{Peer: strings.Repeat("f", 64)}),
		{{Peer: "not a key"}},
		{{Peer: strings.Repeat("a", 64), Relay: "wss://both.example"}},
		{{Relay: "wss://" + strings.Repeat("x", maxRelayURL)}},
	} {
		err := f.app.SetConnections(f.ctx, bad)
		if err == nil || errors.As(err, &rejection) || !reflect.DeepEqual(f.rows(connectionsName), before) {
			t.Fatalf("bad connections accepted: %v", err)
		}
	}
}
