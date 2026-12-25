package app

import (
	"context"
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	updateName    = "update"
	maxUpdateText = 4 << 10
	// forceCancelWait bounds how long a forced update waits for the
	// installs and updates of agents it cancels to end.
	forceCancelWait = 20 * time.Second
)

// ErrNoUpdate is returned by an Updates implementation, possibly wrapped,
// when there is no release it can install.
var ErrNoUpdate = errors.New("app: no release to install")

// ErrUpdateRefused is returned, possibly wrapped, for a release that failed
// to start here before, when the caller did not ask to try it again.
var ErrUpdateRefused = errors.New("this release failed its trial start on this Node")

// ErrAgentsInstalling is ReserveUpdate's while an agent is installed or
// updated, which the Node's restart would cut off.
var ErrAgentsInstalling = errors.New("agents are being installed or updated on this Node")

// ErrUpdateReserved is ReserveUpdate's while another update holds it.
var ErrUpdateReserved = errors.New("an update of this Node is under way")

// Updates finds and installs releases of the Node, which clients see in
// the "update" collection and drive with the "update.*" queries.
type Updates interface {
	// Owner inspection never triggers automatic updates. Applying a plan
	// requires the exact signed release and explicit consent to interrupt turns.
	InspectUpdate(context.Context, bool) (UpdateInfo, string, *apppb.PlannedUpdate, error)
	ApplyUpdate(context.Context, *apppb.PlannedUpdate) (UpdateInfo, error)

	// CheckUpdate starts looking for a release now.
	CheckUpdate() UpdateInfo
	// InstallUpdate starts installing the available release; ErrNoUpdate
	// when there is none it can install, and ErrUpdateRefused when it
	// failed to start here before, unless retrySHA256 identifies it.
	InstallUpdate(ctx context.Context, retrySHA256 string) (UpdateInfo, error)
	// SetUpdateAutoCheck turns the Node's own checks on or off.
	SetUpdateAutoCheck(on bool) (UpdateInfo, error)
}

// UpdateState is where the Node is in finding and installing a release.
type UpdateState int

const (
	UpdateIdle UpdateState = iota
	UpdateChecking
	UpdateDownloading
	UpdateReady
	UpdateError
)

// UpdateInfo is the running build and the newest release, as SetUpdateInfo
// publishes it.
type UpdateInfo struct {
	Version          string
	Built            int64
	Available, Notes string
	State            UpdateState
	Error            string
	AutoCheck        bool
	Checked          time.Time
	Unsupported      string
	Restarts         bool
	OSVersion        string
	Hostname, Arch   string
	// LastFailure is the last release that could not be installed, nil if
	// none; AvailableRefused says the available one is refused for it.
	LastFailure      *apppb.UpdateFailure
	AvailableRefused bool
	AvailableSHA256  string
}

// SetUpdateInfo replaces the "update" collection's row with info.
func (a *App) SetUpdateInfo(ctx context.Context, info UpdateInfo) error {
	return a.update(ctx, func(tx state.Tx) error {
		row := updateRow(info)
		var prev apppb.Update
		if old, ok, err := tx.Get(updateName, "update"); err != nil {
			return err
		} else if ok {
			_ = proto.Unmarshal(old, &prev)
		}
		b, err := proto.Marshal(row)
		if err != nil {
			return err
		}
		if err := tx.Put(updateName, "update", b); err != nil {
			return err
		}
		if row.GetAvailable() != "" && row.GetAvailable() != prev.GetAvailable() {
			return a.nodeUpdateAvailable(tx, row.GetAvailable())
		}
		return nil
	})
}

var updateStates = map[UpdateState]apppb.UpdateState{
	UpdateIdle:        apppb.UpdateState_UPDATE_STATE_IDLE,
	UpdateChecking:    apppb.UpdateState_UPDATE_STATE_CHECKING,
	UpdateDownloading: apppb.UpdateState_UPDATE_STATE_DOWNLOADING,
	UpdateReady:       apppb.UpdateState_UPDATE_STATE_READY,
	UpdateError:       apppb.UpdateState_UPDATE_STATE_ERROR,
}

func updateRow(info UpdateInfo) *apppb.Update {
	var checked int64
	if !info.Checked.IsZero() {
		checked = info.Checked.UnixMilli()
	}
	return &apppb.Update{
		Version: truncate(info.Version, maxUpdateText), Built: info.Built,
		Available: truncate(info.Available, maxUpdateText), Notes: truncate(info.Notes, maxUpdateText),
		State: updateStates[info.State], Error: truncate(info.Error, maxUpdateText),
		AutoCheck: info.AutoCheck, CheckedMs: checked,
		Unsupported: truncate(info.Unsupported, maxUpdateText), Restarts: info.Restarts,
		OsVersion: truncate(info.OSVersion, maxUpdateText),
		Hostname:  truncate(info.Hostname, maxUpdateText), Arch: truncate(info.Arch, maxUpdateText),
		LastFailure: info.LastFailure, AvailableRefused: info.AvailableRefused,
		AvailableSha256: info.AvailableSHA256,
	}
}

// turnsRunning says whether any agent turn runs on this Node.
func (a *App) turnsRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.active) > 0
}

// AuditRequiredUpdate records an install initiated by this Node, without
// attributing it to a client device.
func (a *App) AuditRequiredUpdate(ctx context.Context, version string) error {
	return a.update(ctx, func(tx state.Tx) error {
		return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_REQUIRED_UPDATE, Reason: truncate(version, maxUpdateText)})
	})
}
