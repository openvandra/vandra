package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	updateCheckQuery   = "update.check"
	updateInstallQuery = "update.install"
	updateSetQuery     = "update.set"
)

var noUpdates = &state.Rejection{Code: "unavailable", Message: "this Node manages no updates"}

// updateChecker answers the "update.check" query.
type updateChecker struct{ a *App }

func (h updateChecker) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if err := proto.Unmarshal(args, &apppb.CheckUpdate{}); err != nil {
		return nil, invalid("malformed update.check query")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	return proto.Marshal(updateRow(h.a.Updates.CheckUpdate()))
}

// updateInstaller answers the "update.install" query.
type updateInstaller struct{ a *App }

func (h updateInstaller) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.InstallUpdate
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed update.install query")
	}
	if h.a.Updates == nil {
		return nil, noUpdates
	}
	// Turns running are cut off by the restart that finishes an update;
	// those of agents that carry on are taken up again after it.
	if !q.GetForce() && h.a.turnsRunning() {
		return nil, &state.Rejection{Code: "running", Message: "agent turns are running on this Node"}
	}
	info, err := h.a.Updates.InstallUpdate()
	if errors.Is(err, ErrAgentsInstalling) {
		return nil, &state.Rejection{Code: "installing", Message: ErrAgentsInstalling.Error()}
	}
	if errors.Is(err, ErrNoUpdate) {
		return nil, &state.Rejection{Code: "unavailable", Message: truncate(err.Error(), maxUpdateText)}
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxUpdateText))
	}
	return proto.Marshal(updateRow(info))
}

// updateSetter answers the "update.set" query.
type updateSetter struct{ a *App }

func (h updateSetter) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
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
	return proto.Marshal(updateRow(info))
}
