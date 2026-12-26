package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
)

// failedPath is a device whose every stream fails to open with err.
type failedPath struct{ err error }

func (p failedPath) OpenExtensionStream(context.Context, uint8, ...keywire.StreamOption) (*keywire.Stream, error) {
	return nil, p.err
}

type failedPathNodes struct {
	manyNodes
	err error
}

func (n failedPathNodes) Client(context.Context, keywire.NodeID) (*state.Client, error) {
	return state.NewClient(failedPath{n.err}, state.ClientOptions{Limits: Limits()})
}

// Recovery counts a Node as missing only when no path reached it. A dial
// that failed because somebody declined is an answer, although keywire
// reports it as unreachable too.
func TestExchangeTellsUnreachableFromDeclined(t *testing.T) {
	other := nodeID(2, 0)
	dial := func(last error) error { return fmt.Errorf("%w: node: %w", keywire.ErrUnreachable, last) }
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"no path":         {fmt.Errorf("%w: node", keywire.ErrUnreachable), true},
		"every dial lost": {dial(errors.New("connection refused")), true},
		"dial busy":       {dial(keywire.ErrBusy), false},
		"dial refused":    {dial(keywire.ErrRefused), false},
		"not admitted":    {dial(keywire.ErrNotAdmitted), false},
		"other version":   {dial(keywire.ErrIncompatibleVersion), false},
		"conflicted":      {keywire.ErrConflictedNode, false},
		"rejected":        {&state.Rejection{Code: "unavailable"}, false},
		"local failure":   {errors.New("node: network not ready"), false},
	} {
		a := &App{Nodes: failedPathNodes{manyNodes{self: nodeID(1, 0), others: []NodeInfo{{ID: other}}}, tc.err}}
		_, err := groupTransport{a: a}.exchange(t.Context(), consensusID(other), []byte("{}"))
		if !errors.Is(err, tc.err) || errors.Is(err, consgroup.ErrUnreachable) != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
