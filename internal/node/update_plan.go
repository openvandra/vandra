package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

var errTargetChanged = errors.New("the selected release changed or was withdrawn; check again")

// InspectUpdate deliberately bypasses CheckUpdate's automatic install of
// required releases. An inspection never changes the published state.
func (m *updateManager) InspectUpdate(ctx context.Context, check bool) (app.UpdateInfo, string, *apppb.PlannedUpdate, error) {
	m.mu.Lock()
	info := m.info
	m.mu.Unlock()
	platform := m.updater.Package()
	if !check || info.Unsupported != "" || info.State == app.UpdateReady || info.State == app.UpdateDownloading {
		return info, platform, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	r, ok, err := m.updater.Check(ctx)
	if !ok {
		if err == nil && r.Version == "" {
			err = fmt.Errorf("the signed manifest has no package for %s", platform)
		}
		return info, platform, nil, err
	}
	m.mu.Lock()
	m.describeOffer(&info, r)
	m.mu.Unlock()
	return info, platform, &apppb.PlannedUpdate{Version: r.Version, Built: r.Built, Sha256: r.File.SHA256}, nil
}

func (m *updateManager) ApplyUpdate(ctx context.Context, target *apppb.PlannedUpdate) (app.UpdateInfo, error) {
	var retry string
	if target.RetryRefused {
		retry = target.Sha256
	}
	return m.startInstall(ctx, target, retry)
}

func matchesTarget(r selfupdate.Release, t *apppb.PlannedUpdate) bool {
	return r.Version == t.Version && r.Built == t.Built && r.File.SHA256 == t.Sha256
}

// Only the update has a deadline. Never cancel a turn to meet it.
func (m *updateManager) preparePlanned(ctx context.Context, target *apppb.PlannedUpdate) (func(), error) {
	if m.pauseTurns == nil {
		return nil, errors.New("cannot update without pausing new turns")
	}
	resumeTurns, err := m.pauseTurns(target.GetForce())
	if err != nil {
		return nil, err
	}
	resumeRuns := func() {}
	if m.drain != nil {
		wait, cancel := context.WithTimeout(ctx, updateDrainLimit)
		resumeRuns, err = m.drain(wait)
		if err == nil {
			err = wait.Err()
		}
		cancel()
		if err != nil {
			resumeTurns()
			resumeRuns()
			return nil, fmt.Errorf("update cancelled while waiting for borrowed runs: %w", err)
		}
	}
	resume := func() { resumeTurns(); resumeRuns() }
	check, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	r, ok, err := m.updater.Check(check)
	if err == nil && (!ok || !matchesTarget(r, target)) {
		err = errTargetChanged
	}
	if err == nil {
		err = check.Err()
	}
	if err != nil {
		resume()
		return nil, err
	}
	return resume, nil
}
