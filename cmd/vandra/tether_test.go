package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestTheAppSaysWhetherAgentsCarryOn(t *testing.T) {
	if err := tether(strings.NewReader("noise\nstop\n"), nil); err != nil {
		t.Fatalf("a quitting app's Node ended with %v", err)
	}
	if err := tether(strings.NewReader("noise\n"), nil); !errors.Is(err, app.ErrDetached) {
		t.Fatalf("a Node whose app went ended with %v", err)
	}
	// An app about to relaunch asks for a drain; going meanwhile still
	// leaves agents' turns running.
	relaunching := make(chan struct{}, 1)
	if err := tether(strings.NewReader("drain\ndrain\n"), relaunching); !errors.Is(err, app.ErrDetached) || len(relaunching) != 1 {
		t.Fatalf("a draining Node whose app went ended with %v, asked %d", err, len(relaunching))
	}
}
