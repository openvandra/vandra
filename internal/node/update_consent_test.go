package node

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/node/selfupdate"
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
