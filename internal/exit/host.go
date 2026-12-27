package exit

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Host keeps only grants and their usage. The process owning it also owns
// the local control socket; CLI commands never mutate its files concurrently.
type Host struct {
	mu      sync.Mutex
	file    grantFile
	records map[string]*hostGrant
	turns   map[string]map[*hostTurn]struct{}
	tokens  *keywire.Network
	// draining refuses new runs, as busy, while those running finish
	// before the process restarts for an update.
	draining bool
	stopped  bool
	runs     sync.WaitGroup
	cutoff   context.Context
	force    context.CancelFunc
	// name is what borrowers call this Exit: the lending machine's name.
	name string
	// hideErrors keeps the engine's own words of a failure from borrowers.
	hideErrors atomic.Bool
	Server     Server
	Reach      func() (*apppb.ExitOffer, error)
}
type hostTurn struct{ cancel context.CancelFunc }

func OpenHost(dir string) (*Host, error) {
	f := grantFile{path: filepath.Join(dir, "grants.json")}
	records, err := f.load()
	if err != nil {
		return nil, err
	}
	cutoff, force := context.WithCancel(context.Background())
	return &Host{file: f, records: records, turns: map[string]map[*hostTurn]struct{}{}, cutoff: cutoff, force: force}, nil
}
func refused() error {
	return &state.Rejection{Code: "forbidden", Message: "Exit grant does not allow this request"}
}

func (h *Host) Use(ctx context.Context, agent, id string) error {
	allowed, own := h.Available(ctx, agent)
	if !allowed || id == "" && !own {
		return refused()
	}
	return nil
}
func (h *Host) AnswersBridges(ctx context.Context, agent string) (bool, bool) {
	return h.Available(ctx, agent)
}
func (h *Host) Available(ctx context.Context, agent string) (bool, bool) {
	if availability, ok := h.Server.Engines.(interface {
		Available(context.Context, string) (bool, bool)
	}); ok {
		return availability.Available(ctx, agent)
	}
	return false, false
}

// SetName sets the name offers carry and borrowers are told on refresh.
func (h *Host) SetName(name string) error {
	if !keywire.ValidName(name) || strings.TrimSpace(name) == "" {
		return errors.New("invalid Exit name")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.name = name
	return nil
}

// SetHideEngineErrors chooses whether borrowers are told a failure only
// in the Exit's own words, from their next event on.
func (h *Host) SetHideEngineErrors(hide bool) { h.hideErrors.Store(hide) }

func (h *Host) HidesEngineErrors() bool { return h.hideErrors.Load() }

func (h *Host) Name() string { h.mu.Lock(); defer h.mu.Unlock(); return h.name }

func (h *Host) Bind(network *keywire.Network) { h.mu.Lock(); defer h.mu.Unlock(); h.tokens = network }
