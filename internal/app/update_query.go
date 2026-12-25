package app

import (
	"context"
	"errors"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	updateCheckQuery   = "node.checkUpdate"
	updateInstallQuery = "node.installUpdate"
	updateSetQuery     = "node.setUpdate"
)

var noUpdates = &state.Rejection{Code: "unavailable", Message: "this Node manages no updates"}

var updateRefused = &state.Rejection{Code: "refused", Message: ErrUpdateRefused.Error() + "; ask to retry it to install it anyway"}

var updateChanged = &state.Rejection{Code: "changed", Message: "Check for updates and confirm the selected package again."}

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
		u, err := h.a.inspectAndApply(ctx, self, false, updateConsent{})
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
	var retry string
	if q.RetryRefused {
		if len(q.RetrySha256) != 64 {
			return nil, updateChanged
		}
		retry = strings.ToLower(q.RetrySha256)
	}
	if _, token := tokenFrom(ctx, peer); token {
		_, self := h.a.self()
		u, err := h.a.inspectAndApply(ctx, self, true, updateConsent{force: q.Force, retrySHA256: retry})
		if err != nil {
			return nil, err
		}
		return proto.Marshal(u)
	}
	if retry != "" {
		current, _, _, err := h.a.Updates.InspectUpdate(ctx, false)
		if err != nil || current.AvailableSHA256 != retry {
			return nil, updateChanged
		}
	}
	if err := h.a.prepareNodeUpdate(ctx, q.Force); err != nil {
		return nil, err
	}
	info, err := h.a.Updates.InstallUpdate(ctx, retry)
	if errors.Is(err, ErrAgentsInstalling) {
		return nil, &state.Rejection{Code: "installing", Message: ErrAgentsInstalling.Error()}
	}
	if errors.Is(err, ErrUpdateRefused) {
		return nil, updateRefused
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

// Only an explicit Update anyway may cancel agent installers. A verifying
// installer cannot be cancelled, so the Node must still reserve the update.
func (a *App) prepareNodeUpdate(ctx context.Context, force bool) error {
	if !force {
		if a.turnsRunning() {
			return &state.Rejection{Code: "running", Message: "agent turns are running on this Node"}
		}
		return ctx.Err()
	}
	wait, cancel := context.WithTimeout(ctx, forceCancelWait)
	defer cancel()
	err := a.cancelOperations(wait)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if wait.Err() != nil {
		return &state.Rejection{Code: "installing", Message: ErrAgentsInstalling.Error()}
	}
	return err
}
