package app_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
)

type delayedStop struct {
	app.Agent
	cancelled chan struct{}
	release   chan struct{}
}

func (*delayedStop) Permissions() []*apppb.PermissionLevel { return nil }

func (p *delayedStop) StopForArchive(ctx context.Context, s app.SessionRef) error {
	if s.ID == "release" {
		select {
		case <-p.cancelled:
			close(p.release)
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("stop cancellation never reached the plugin")
		}
	}
	<-ctx.Done()
	close(p.cancelled)
	select {
	case <-p.release:
		return nil
	case <-time.After(2 * time.Second):
		return errors.New("archive kept waiting for the plugin reply")
	}
}

func TestArchiveDelayedRPC(t *testing.T) {
	if os.Getenv("VANDRA_TEST_DELAYED_STOP") == "1" {
		err := agentplugin.Serve(func(context.Context, agentplugin.Init) (app.Agent, error) {
			return &delayedStop{cancelled: make(chan struct{}), release: make(chan struct{})}, nil
		}, os.Stdin, os.Stdout)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	plugin, err := agentplugin.Start(t.Context(), "delayed", []string{os.Args[0], "-test.run=^TestArchiveDelayedRPC$"}, agentplugin.Init{
		Dir: t.TempDir(), ExtraEnv: []string{"VANDRA_TEST_DELAYED_STOP=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer plugin.Close()
	app.CheckArchiveRPC(t, plugin)
}
