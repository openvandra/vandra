package exit

import (
	"context"
	"errors"
	"testing"

	"github.com/openvandra/vandra/internal/bridge"
)

type deniedGrant struct {
	Grants
	err error
}

func (g deniedGrant) Use(context.Context, string, string) error { return g.err }

type availableEngine struct{ Engines }

func (availableEngine) Engine(string) bridge.Engine { return idleEngine{} }

type idleEngine struct{ bridge.Engine }

func TestResolveChecksGrantBeforeOwnSignInOrProvider(t *testing.T) {
	denied := errors.New("bridge use denied")
	h := Server{Grants: deniedGrant{err: denied}, Engines: availableEngine{}}
	for _, provider := range []string{"", "provider"} {
		_, _, err := h.Resolve(context.Background(), "agent", provider)
		if !errors.Is(err, denied) {
			t.Fatalf("provider %q: %v", provider, err)
		}
	}
}
