package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
	"github.com/openvandra/vandra/internal/webui"
)

// minUpdater is the oldest updater this build lets install it, by its
// node.TrialProtocol. Raise it for a build an older one would harm the
// Node's data with.
const minUpdater = 1

// runUpdateTrial is how a Node asks the release it is about to install
// whether it starts here: update-trial --protocol N --dir DIR -- <the Node's options>.
// The options are only read; what runs is a Node of its own in DIR. It is
// not for people to run, and ends when standard input closes.
func runUpdateTrial(args []string, in io.Reader, out io.Writer) error {
	go func() {
		_, _ = io.Copy(io.Discard, in)
		os.Exit(1)
	}()
	fl := flag.NewFlagSet(node.TrialCommand, flag.ContinueOnError)
	dir := fl.String("dir", "", "directory for the trial")
	protocol := fl.Int("protocol", 0, "version of the updater that asks")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("--dir is required")
	}
	report := node.TrialReport{Version: buildVersion(), Built: buildStamp()}
	if *protocol < minUpdater {
		report.Decline(apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_UPDATER)
	} else {
		tryRelease(context.Background(), *dir, fl.Args(), &report)
	}
	return json.NewEncoder(out).Encode(report)
}

func tryRelease(ctx context.Context, dir string, args []string, report *node.TrialReport) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	o, err := parseNode(args, flag.ContinueOnError)
	if err == nil && !*o.witness {
		_, err = o.management(app.NativeSignIn{})
	}
	if err != nil {
		report.Fail("options", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_OPTIONS, err)
		return
	}
	const failed = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
	exe, err := os.Executable()
	if err != nil {
		report.Fail("agent", failed, err)
		return
	}
	// An agent of the release's own shows it can start its plugins.
	const agent = "fake"
	plugin, err := startPlugin(ctx, agent, []string{exe, pluginCommand, agent}, node.TrialNodeDir(dir), agentplugin.Init{})
	if err != nil {
		reason := failed
		if errors.Is(err, agentplugin.ErrStartupPanic) {
			reason = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED
		}
		report.Fail("agent", reason, err)
		return
	}
	defer plugin.Close()
	if stage, err := node.Trial(ctx, dir, app.Offered{ID: agent, Name: "Fake agent", Agent: plugin}, webui.FS(), log); err != nil {
		report.Fail(stage, failed, err)
	}
}
