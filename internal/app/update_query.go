package app

import (
	"context"
	"errors"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	updateCheckQuery   = "node.checkUpdate"
	updateInstallQuery = "node.installUpdate"
	updateSetQuery     = "node.setUpdate"
)

var noUpdates = &state.Rejection{Code: "unavailable", Message: "this Node manages no updates"}

// updateChecker answers the "update.check" query.
type updateChecker struct{ a *App }

func (h updateChecker) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := proto.Unmarshal(args, &apppb.CheckUpdate{}); err != nil {
		return nil, invalid("malformed update.check query")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	if _, token := tokenFrom(ctx, peer); token {
		_, self := h.a.self()
		u, err := h.a.inspectAndApply(ctx, self, false, false)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(u)
	}
	info := h.a.Updates.CheckUpdate()
	if h.a.srv != nil {
		if err := h.a.SetUpdateInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(updateRow(info))
}

// updateInstaller answers the "update.install" command.
type updateInstaller struct{ a *App }

func (h updateInstaller) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.InstallUpdate
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed update.install query")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	if _, token := tokenFrom(ctx, peer); token {
		_, self := h.a.self()
		u, err := h.a.inspectAndApply(ctx, self, true, q.Force)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(u)
	}
	// Turns running are cut off by the restart that finishes an update;
	// those of agents that carry on are taken up again after it.
	if !q.GetForce() && h.a.turnsRunning() {
		return nil, &state.Rejection{Code: "running", Message: "agent turns are running on this Node"}
	}
	// Forced, it cancels the installs and updates of agents it would
	// otherwise wait for; one that has not ended in time still refuses it.
	if q.GetForce() {
		wait, cancel := context.WithTimeout(ctx, forceCancelWait)
		err := h.a.cancelOperations(wait)
		cancel()
		if err != nil && wait.Err() == nil {
			return nil, err
		}
	}
	info, err := h.a.Updates.InstallUpdate(ctx)
	if errors.Is(err, ErrAgentsInstalling) {
		return nil, &state.Rejection{Code: "installing", Message: ErrAgentsInstalling.Error()}
	}
	if errors.Is(err, ErrNoUpdate) {
		return nil, &state.Rejection{Code: "unavailable", Message: truncate(err.Error(), maxUpdateText)}
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxUpdateText))
	}
	if h.a.srv != nil {
		if err := h.a.SetUpdateInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(updateRow(info))
}

// updateSetter answers the "update.set" command.
type updateSetter struct{ a *App }

func (h updateSetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.SetUpdate
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed update.set query")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	info, err := h.a.Updates.SetUpdateAutoCheck(q.GetAutoCheck())
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxUpdateText))
	}
	if h.a.srv != nil {
		if err := h.a.SetUpdateInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(updateRow(info))
}
