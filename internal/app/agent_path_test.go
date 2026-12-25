package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// observeGiven sees a program at q.Chosen while there is a file there.
func observeGiven(_ context.Context, q agentfind.Query) (agentfind.Observation, error) {
	inst := &apppb.AgentInstallation{Id: "dddddddddddddddd", Path: q.Chosen, Found: apppb.AgentFound_AGENT_FOUND_CHOSEN, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE}
	if _, err := os.Stat(q.Chosen); err != nil {
		inst.Availability = apppb.AgentAvailability_AGENT_AVAILABILITY_MISSING
	}
	return agentfind.Observation{Installation: inst, Fingerprint: "given"}, nil
}

func TestAProgramGivenByHandRunsAndIsNeverReplaced(t *testing.T) {
	f, machine := newManagedWith(t, func(m *manager, _ *fakeMachine) { m.observe = observeGiven })
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	f.app.mgr.reconcile(f.ctx)
	program := filepath.Join(t.TempDir(), "alpha")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.rejectManage("invalid", "agent.configure", &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Path: proto.String("alpha")})
	f.rejectManage("invalid", "agent.configure", &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Path: proto.String(program + ".none")})
	f.rejectManage("invalid", "agent.configure", &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Path: proto.String(program), Installation: proto.String("")})
	if err := f.manage("agent.configure", member, &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Path: proto.String(program)}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	if l := machine.launches[len(machine.launches)-1]; l.Program != program {
		t.Fatalf("launched %+v", l)
	}
	if c := f.config("alpha"); c.GetInstallation() != "dddddddddddddddd" {
		t.Fatalf("the program given is not the chosen installation: %v", c)
	}
	var found apppb.AgentInstallations
	if err := proto.Unmarshal(f.rows(agentInstallations)["alpha"], &found); err != nil || len(found.GetCandidates()) != 1 || found.GetCandidates()[0].GetPath() != program {
		t.Fatalf("candidates %v, %v", &found, err)
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	started := machine.started()
	f.app.mgr.reconcile(f.ctx)
	if f.offers("alpha") || machine.started() != started {
		t.Fatal("a program given that went missing was replaced by one found")
	}
	if err := f.manage("agent.configure", member, &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 2, Path: proto.String("")}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	if l := machine.launches[len(machine.launches)-1]; !f.offers("alpha") || l.Program != "/opt/alpha/1" {
		t.Fatalf("after the path was cleared: launched %+v", l)
	}
}

func TestOnlyARecipesAgentTakesAProgramPath(t *testing.T) {
	f, _ := newManaged(t)
	f.rejectManage("invalid", "agent.add", &apppb.AddAgent{Id: "mine", Source: &apppb.AddAgent_Custom{Custom: &apppb.CustomAgent{Executable: "/opt/mine"}}, Path: proto.String("/opt/other")})
}

func TestChoosingAnotherPathToTheSameProgramSwitchesInstallation(t *testing.T) {
	const alias = "bbbbbbbbbbbbbbbb"
	f, machine := newManagedWith(t, func(_ *manager, machine *fakeMachine) {
		machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
		machine.programs["alpha"] = append(machine.programs["alpha"], agentfind.Observation{
			Installation: &apppb.AgentInstallation{Id: alias, Path: "/opt/bin/alpha", Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE},
			Fingerprint:  "1",
		})
	})
	f.app.mgr.reconcile(f.ctx)
	if err := f.manage("agent.configure", member, &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Installation: proto.String(alias)}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.reconcile(f.ctx)
	machine.mu.Lock()
	launches := append([]AgentLaunch(nil), machine.launches...)
	machine.mu.Unlock()
	if len(launches) != 2 || launches[1].Program != "/opt/bin/alpha" {
		t.Fatalf("after choosing the alias: launched %+v", launches)
	}
	var row apppb.Agent
	if err := proto.Unmarshal(f.rows(agents)["alpha"], &row); err != nil || row.GetInstallation() != alias {
		t.Fatalf("offered installation %q, want %q: %v", row.GetInstallation(), alias, err)
	}
}
