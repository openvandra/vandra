package agentplugin

import (
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestSessionModelReadDoesNotRestartPlugin(t *testing.T) {
	p := &Plugin{
		name: "test",
		log:  slog.Default(),
		argv: []string{os.Args[0]},
		init: Init{Dir: t.TempDir()},
		info: &apppb.PluginInfo{Capabilities: []string{capModels, capDiscoverModels, capSessionModels}},
	}
	t.Setenv(asPlugin, "1")
	defer p.Close()
	if _, err := p.Models(t.Context()); !errors.Is(err, ErrStopped) || p.c != nil {
		t.Fatalf("passive read started a plugin or returned the wrong error: %v", err)
	}
}
