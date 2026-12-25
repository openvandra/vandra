package main

import (
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestAListOfAgentsAddsThoseAloneAndAutoAddsWhatIsFound(t *testing.T) {
	m, err := agentManagement("claude,fake", []string{"mine=/opt/mine --serve"}, nil, t.TempDir(), app.NativeSignIn{})
	if err != nil {
		t.Fatal(err)
	}
	if m.Automatic || len(m.Given) != 3 {
		t.Fatalf("a list of agents: automatic %v, given %+v", m.Automatic, m.Given)
	}
	if g := m.Given[0]; g.Recipe != "claude" || len(g.Argv) != 0 {
		t.Fatalf("claude given as %+v", g)
	}
	if g := m.Given[2]; g.ID != "mine" || len(g.Argv) != 2 || g.Argv[1] != "--serve" {
		t.Fatalf("a plugin given as %+v", g)
	}
	m, err = agentManagement("auto", nil, nil, t.TempDir(), app.NativeSignIn{})
	if err != nil || !m.Automatic || len(m.Given) != 0 {
		t.Fatalf("auto: %+v, %v", m, err)
	}
	if _, err := agentManagement("claude,nope", nil, nil, t.TempDir(), app.NativeSignIn{}); err == nil {
		t.Fatal("an unknown agent was accepted")
	}
}

func TestACustomACPAgentsArgumentsArriveAsTheyAre(t *testing.T) {
	m, err := agentManagement("auto", nil, []string{"mine=/opt/mine $(rm -rf ~) a;b|c * `id` >out"}, t.TempDir(), app.NativeSignIn{})
	if err != nil {
		t.Fatal(err)
	}
	g := m.Given[0]
	if !g.ACP || g.ID != "mine" {
		t.Fatalf("given %+v", g)
	}
	argv, program, err := pluginArgv("/bin/vandra", app.AgentLaunch{ID: g.ID, ACP: true, Argv: g.Argv})
	if err != nil || program != "" {
		t.Fatal(err, program)
	}
	id, got, err := acpArgs(argv[3:])
	// Split at spaces alone: nothing is expanded, substituted or redirected.
	want := []string{"/opt/mine", "$(rm", "-rf", "~)", "a;b|c", "*", "`id`", ">out"}
	if err != nil || id != "mine" || !slices.Equal(got, want) {
		t.Fatalf("the ACP plugin was given %q %q, %v; want %q", id, got, err, want)
	}
}
