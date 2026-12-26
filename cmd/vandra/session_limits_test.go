package main

import (
	"flag"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// A Node started with no limit flags sizes them by the host, as the app,
// the service and a self-update all start it.
func TestNodeStartsWithDefaultSessionLimits(t *testing.T) {
	fl := flag.NewFlagSet("node", flag.ContinueOnError)
	limits := sessionLimitFlags(fl)
	if err := fl.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if got := limits(); got != (app.SessionLimits{}) {
		t.Fatalf("default limits = %+v", got)
	}
	// Startup gets past the limits to the HTTPS check after them.
	if err := runNode([]string{"--https-listen", ":7443"}); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("node with default limits: %v", err)
	}
}
