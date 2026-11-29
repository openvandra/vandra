//go:build windows

package agentfind

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// TestMain lets the test binary stand in for node.
func TestMain(m *testing.M) {
	if os.Getenv("VANDRA_AGENTFIND_NODE") == "1" {
		fmt.Println("9.8.7 (Fake Agent)")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestAnNPMShimIsAskedItsVersionThroughNode(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "npm & co")
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(prefix, "node.exe"), string(binary))
	write(t, filepath.Join(prefix, "fake-agent.cmd"), `"%_prog%" "%dp0%\node_modules\fake-agent\cli.js" %*`)
	write(t, filepath.Join(prefix, "node_modules", "fake-agent", "cli.js"), "")
	t.Setenv("VANDRA_AGENTFIND_NODE", "1")
	f := newFinder(hostSystem(), t.TempDir(), func(k string) string {
		if k == "PATH" {
			return prefix
		}
		return ""
	})
	obs, err := f.Find(context.Background(), Query{Names: []string{"FAKE-AGENT"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 1 || obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		t.Fatalf("found %v", obs)
	}
	if v := obs[0].Installation.Version; v != "9.8.7" {
		t.Fatalf("version %q", v)
	}
}

func TestTheRegistryHasAMachinePath(t *testing.T) {
	f := newFinder(hostSystem(), t.TempDir(), os.Getenv)
	f.registry = hostRegistry
	if len(f.registryDirs()) == 0 {
		t.Fatal("no Path read from the registry")
	}
}
