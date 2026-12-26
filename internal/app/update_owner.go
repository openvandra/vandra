package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	inspectUpdateQuery = "node.inspectUpdate"
	applyUpdateCommand = "node.applyUpdate"
)

type ownerUpdate struct{ a *App }

func (a *App) runningSessions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(maps.Keys(a.active))
}

// PauseTurns closes admission under the same lock that admits a step.
// A step may have committed its start but not yet published it in active.
func (a *App) PauseTurns(force bool) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if (!force && len(a.active) != 0) || a.stepping || a.turnPause != nil {
		return nil, errors.New("a turn is running or starting; retry once idle")
	}
	a.turnPause = make(chan struct{})
	return sync.OnceFunc(func() {
		a.mu.Lock()
		close(a.turnPause)
		a.turnPause = nil
		a.mu.Unlock()
	}), nil
}

func (h ownerUpdate) Query(ctx context.Context, _ keywire.Peer, b []byte) ([]byte, error) {
	var q apppb.InspectUpdate
	if proto.Unmarshal(b, &q) != nil {
		return nil, invalid("invalid update inspection")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	info, platform, target, err := h.a.Updates.InspectUpdate(ctx, q.Check)
	if err != nil {
		info.State, info.Error = UpdateError, err.Error()
	} else if q.Check && info.State == UpdateError {
		// An older failed install is unrelated to this read-only check.
		info.State, info.Error = UpdateIdle, ""
	}
	return proto.Marshal(&apppb.UpdateInspection{Current: updateRow(info), Platform: platform, Target: target, Running: h.a.runningSessions()})
}

func (h ownerUpdate) apply(ctx context.Context, _ keywire.Peer, b []byte) ([]byte, error) {
	var q apppb.PlannedUpdate
	if proto.Unmarshal(b, &q) != nil || q.Version == "" || len(q.Version) > 64 || q.Built <= 0 || len(q.Sha256) != 64 {
		return nil, invalid("expected a signed release selection")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	if err := h.a.prepareNodeUpdate(ctx, q.Force); err != nil {
		return nil, err
	}
	info, err := h.a.Updates.ApplyUpdate(ctx, &q)
	if errors.Is(err, ErrAgentsInstalling) {
		return nil, &state.Rejection{Code: "installing", Message: err.Error()}
	}
	if errors.Is(err, ErrUpdateRefused) {
		return nil, updateRefused
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxUpdateText))
	}
	return proto.Marshal(&apppb.UpdateInspection{Current: updateRow(info)})
}

// OwnerUpdate routes a single authorized operation. A network request always
// terminates here and cannot select another Node.
func (a *App) OwnerUpdate(ctx context.Context, id keywire.NodeID, check bool, target *apppb.PlannedUpdate) (*apppb.UpdateInspection, error) {
	var b []byte
	var err error
	local := a.isSelf(id)
	var cl *state.Client
	if !local {
		cl, err = a.Nodes.Client(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	if target != nil {
		args := mustMarshal(target)
		if local {
			b, err = (ownerUpdate{a}).apply(ctx, keywire.Peer{}, args)
		} else {
			b, err = cl.CommandResult(ctx, [16]byte(uri.NewID()), applyUpdateCommand, args)
		}
	} else {
		args := mustMarshal(&apppb.InspectUpdate{Check: check})
		if local {
			b, err = (ownerUpdate{a}).Query(ctx, keywire.Peer{}, args)
		} else {
			b, err = cl.Query(ctx, inspectUpdateQuery, args)
		}
	}
	if err != nil {
		return nil, err
	}
	var result apppb.UpdateInspection
	if proto.Unmarshal(b, &result) != nil || result.Current == nil {
		return nil, errors.New("invalid update status")
	}
	return &result, nil
}
