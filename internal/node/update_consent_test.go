package node

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
	"google.golang.org/protobuf/proto"
)

func TestDeviceRetryAfterOfferChanged(t *testing.T) {
	manager := newUpdateManager(t.Context(), shortDir(t), 100, UpdateConfig{Manifest: "https://127.0.0.1:0"}, slog.New(slog.DiscardHandler), func(app.UpdateInfo) {})
	manager.info.Unsupported = ""
	tried := 0
	manager.try = func(context.Context, string, selfupdate.Release) error {
		tried++
		return nil
	}
	for _, digest := range []string{strings.Repeat("a", 64), strings.Repeat("b", 64)} {
		release := selfupdate.Release{Version: "2", Built: 200}
		release.File.SHA256 = digest
		manager.state = manager.state.failed(release, apppb.UpdateStage_UPDATE_STAGE_TRIAL, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED, false, time.Now())
		manager.offer(release)
	}
	device := updateDevice(t, manager)
	args, err := proto.Marshal(&apppb.InstallUpdate{Force: true, RetryRefused: true, RetrySha256: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = device.CommandResult(ctx(t), [16]byte{1}, "node.installUpdate", args)
	manager.wg.Wait()
	if err == nil || tried != 0 || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("stale confirmation: %v, trials: %d", err, tried)
	}
}

func TestUpdateHistoryLimitAfterReload(t *testing.T) {
	var state updateState
	now := time.Now()
	for i := 1; i <= 10; i++ {
		r := selfupdate.Release{Version: "3", Built: 300}
		r.File.SHA256 = fmt.Sprintf("%064x", i)
		state = state.failed(r, apppb.UpdateStage_UPDATE_STAGE_TRIAL, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED, true, now)
	}
	dir := t.TempDir()
	if err := state.installed(strings.Repeat("f", 64)).save(dir); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadUpdateState(dir, 200)
	if err != nil || len(loaded.Refused) != 8 || len(loaded.Earlier) != 8 {
		t.Fatalf("history: %+v %v", loaded, err)
	}
	for i := 1; i <= 10; i++ {
		digest := fmt.Sprintf("%064x", i)
		if loaded.refuses(digest) != (i > 2) || (loaded.failureFor(digest) != nil) != (i > 2) {
			t.Errorf("wrong retention for %d", i)
		}
	}
	if current, err := loadUpdateState(dir, 300); err != nil || len(current.Earlier)+len(current.Refused) != 0 {
		t.Fatalf("obsolete history: %+v %v", current, err)
	}
}

func TestUpdateClockRollback(t *testing.T) {
	now := time.Now()
	release := selfupdate.Release{Version: "2", Built: 200}
	release.File.SHA256 = strings.Repeat("a", 64)
	state := updateState{}.failed(release, apppb.UpdateStage_UPDATE_STAGE_TRIAL, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED, true, now)
	if state.waits(release.File.SHA256, now.Add(-time.Second)) {
		t.Error("clock rollback prolonged the wait")
	}
	if !state.waits(release.File.SHA256, now.Add(23*time.Hour+31*time.Minute)) {
		t.Error("rounded a decline down to the nearest check")
	}
}
