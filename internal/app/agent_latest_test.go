package app

import (
	"context"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/agentcatalog"
	"github.com/Bowl42/vandra/internal/app/internal/agentfind"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// releases answers checks with version, counting what it was asked.
type releases struct {
	mu        sync.Mutex
	version   string
	installed []string
}

func (r *releases) check(_ context.Context, _ agentcatalog.Source, installed string) *apppb.AgentLatest {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed = append(r.installed, installed)
	return &apppb.AgentLatest{Version: r.version, CheckedMs: 1}
}

func (r *releases) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.installed...)
}

func TestNewestReleasesOfAddedAgentsAreChecked(t *testing.T) {
	rel := &releases{version: "2.0.0"}
	f, _ := newManagedWith(t, func(m *manager, machine *fakeMachine) {
		m.check = rel.check
		m.newer = func(installed, latest string) *bool { b := installed < latest; return &b }
		npm := func(id, version string) []agentfind.Observation {
			return []agentfind.Observation{{Fingerprint: version, Installation: &apppb.AgentInstallation{Id: id, Path: "/opt/" + id, Version: version,
				Method: apppb.InstallMethod_INSTALL_METHOD_NPM, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE}}}
		}
		machine.programs["alpha"] = npm("aaaaaaaaaaaaaaaa", "1.0.0")
		machine.programs["beta"] = npm("bbbbbbbbbbbbbbbb", "1.0.0")
	})
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.checkLatest(f.ctx)
	var row apppb.AgentInstallations
	if err := proto.Unmarshal(f.rows(agentInstallations)["alpha"], &row); err != nil {
		t.Fatal(err)
	}
	if l := row.GetCandidates()[0].GetLatest(); l.GetVersion() != "2.0.0" || !l.GetNewer() {
		t.Fatalf("latest of an added agent: %v", l)
	}
	for _, v := range rel.asked() {
		if v != "1.0.0" {
			t.Fatalf("asked with %q", v)
		}
	}
	if len(rel.asked()) == 0 {
		t.Fatal("no release was asked for")
	}
	if err := f.manage("agent.remove", member, &apppb.RemoveAgent{Id: "alpha", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	n := len(rel.asked())
	f.app.mgr.checkLatest(f.ctx)
	if len(rel.asked()) != n {
		t.Fatal("the newest release of a removed agent was asked for")
	}
}

// An agent updated to the newest release since it was learned is not
// offered that release again until the next check.
func TestAnUpdatedAgentIsNotOfferedTheReleaseItHas(t *testing.T) {
	rel := &releases{version: "2.0.0"}
	var machine *fakeMachine
	npm := func(version string) []agentfind.Observation {
		return []agentfind.Observation{{Fingerprint: version, Installation: &apppb.AgentInstallation{Id: "aaaaaaaaaaaaaaaa", Path: "/opt/alpha", Version: version,
			Method: apppb.InstallMethod_INSTALL_METHOD_NPM, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE}}}
	}
	f, _ := newManagedWith(t, func(m *manager, fm *fakeMachine) {
		machine = fm
		m.check = rel.check
		m.newer = func(installed, latest string) *bool { b := installed < latest; return &b }
		fm.programs["alpha"] = npm("1.0.0")
	})
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.checkLatest(f.ctx)
	machine.mu.Lock()
	machine.programs["alpha"] = npm("2.0.0")
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	var row apppb.AgentInstallations
	if err := proto.Unmarshal(f.rows(agentInstallations)["alpha"], &row); err != nil {
		t.Fatal(err)
	}
	inst := row.GetCandidates()[0]
	if inst.GetVersion() != "2.0.0" || inst.GetLatest().GetNewer() {
		t.Fatalf("after updating: %v", inst)
	}
}
