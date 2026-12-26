//go:build agentupdatereal

package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Run by scripts/test-agent-update.sh, in a container whose home holds an
// older release of each agent, installed by its vendor's own installer.
// The Node's own manager finds them, asks their vendors for the newest
// release and updates them; only the agents' plugins are fakes.

// realUpdates is a Node managing the agents installed on this machine,
// with what each update was planned to run, by operation id.
type realUpdates struct {
	*fixture
	mu   sync.Mutex
	argv map[string][]string
}

func newRealUpdates(t *testing.T) *realUpdates {
	was := fixtureLife
	fixtureLife = 15 * time.Minute
	t.Cleanup(func() { fixtureLife = was })
	u := &realUpdates{argv: map[string][]string{}}
	u.fixture = newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.mgr = a.ownManager(&AgentManagement{Automatic: true, Launch: func(context.Context, AgentLaunch) (Agent, error) { return newGate(t), nil }})
		a.manager = a.mgr
		plan := a.mgr.plan
		a.mgr.plan = func(ctx context.Context, op *apppb.AgentOperation, r agentcatalog.Recipe, m agentcatalog.Method, inst *apppb.AgentInstallation, dir string) (plannedOperation, error) {
			p, err := plan(ctx, op, r, m, inst, dir)
			u.mu.Lock()
			u.argv[op.GetId()] = p.Spec.Argv
			u.mu.Unlock()
			return p, err
		}
		devices := newFakeDevices()
		devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
		a.Devices = devices
	})
	u.app.mgr.reconcile(u.ctx)
	u.app.mgr.checkLatest(u.ctx)
	return u
}

// installation is agent's one installation as published.
func (u *realUpdates) installation(agent string) *apppb.AgentInstallation {
	u.t.Helper()
	var row apppb.AgentInstallations
	if err := proto.Unmarshal(u.rows(agentInstallations)[agent], &row); err != nil {
		u.t.Fatal(err)
	}
	if len(row.GetCandidates()) != 1 {
		u.t.Fatalf("%s: installations %v", agent, row.GetCandidates())
	}
	return row.GetCandidates()[0]
}

// update updates agent's installation as a member device would, and
// waits for the operation to end.
func (u *realUpdates) update(agent, opID string) *apppb.AgentOperation {
	u.t.Helper()
	inst := u.installation(agent)
	if err := u.manage("agent.update", member, &apppb.UpdateAgent{OperationId: opID, Agent: agent, ExpectedRevision: u.config(agent).GetRevision(), Installation: inst.GetId()}); err != nil {
		u.t.Fatalf("%s: agent.update: %v", agent, err)
	}
	for {
		op := u.operation(opID)
		switch op.GetPhase() {
		case apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, apppb.AgentPhase_AGENT_PHASE_FAILED, apppb.AgentPhase_AGENT_PHASE_CANCELED:
			if op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_SUCCEEDED {
				page, _ := u.app.mgr.logs.ReadLog(u.ctx, member, operationLogPrefix+opID, 0, 200, 1<<20)
				for _, e := range page.Entries {
					u.t.Logf("%s: %s", agent, e)
				}
				u.t.Fatalf("%s: update ended %v: %v", agent, op.GetPhase(), op.GetError())
			}
			return op
		}
		if u.ctx.Err() != nil {
			u.t.Fatalf("%s: update stays %v", agent, op.GetPhase())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (u *realUpdates) planned(opID string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.argv[opID]
}

// realUpdateCases are the agents updated, each with how it was installed,
// by the operation id given.
var realUpdateCases = []struct {
	agent, op string
	method    apppb.InstallMethod
}{
	{"claude", "aaaaaaaaaaaaaaaaaaaaaaaaaa", apppb.InstallMethod_INSTALL_METHOD_NATIVE},
	{"codex", "bbbbbbbbbbbbbbbbbbbbbbbbba", apppb.InstallMethod_INSTALL_METHOD_NATIVE},
	{"agy", "ccccccccccccccccccccccccca", apppb.InstallMethod_INSTALL_METHOD_NATIVE},
	{"pi", "ddddddddddddddddddddddddda", apppb.InstallMethod_INSTALL_METHOD_NPM},
}

// toNewest has agent's installation, found as method and older than the
// newest release, updated by operation op to the newest.
func (u *realUpdates) toNewest(agent, op string, method apppb.InstallMethod) {
	t := u.t
	t.Helper()
	before := u.installation(agent)
	t.Logf("%s: %s %v version %q target %q, newest %q", agent, before.GetPath(), before.GetMethod(), before.GetVersion(), before.GetTarget(), before.GetLatest().GetVersion())
	if before.GetMethod() != method || !before.GetUpdatable() {
		t.Fatalf("%s: found as %v, updatable %v", agent, before.GetMethod(), before.GetUpdatable())
	}
	if !before.GetLatest().GetNewer() {
		t.Fatalf("%s: %q is not called older than the newest, %v", agent, before.GetVersion(), before.GetLatest())
	}
	u.update(agent, op)
	argv := u.planned(op)
	if method == apppb.InstallMethod_INSTALL_METHOD_NATIVE && (len(argv) == 0 || argv[0] != before.GetPath()) {
		t.Fatalf("%s: update ran %q, not the installation's own program %s", agent, argv, before.GetPath())
	}
	after := u.installation(agent)
	t.Logf("%s: updated by %q to version %q target %q", agent, argv, after.GetVersion(), after.GetTarget())
	if after.GetId() != before.GetId() || after.GetVersion() == before.GetVersion() || after.GetLatest().GetNewer() {
		t.Fatalf("%s: after the update %v, before %v", agent, after, before)
	}
	if after.GetVersion() != before.GetLatest().GetVersion() {
		t.Fatalf("%s: updated to %q, the newest is %q", agent, after.GetVersion(), before.GetLatest().GetVersion())
	}
}

func TestRealOlderReleasesUpdateToTheNewest(t *testing.T) {
	u := newRealUpdates(t)
	home, _ := os.UserHomeDir()
	// agy is updated twice: by its terminal agent, then, put back, by the
	// locate-only one, which never asks its version.
	agyProgram := filepath.Join(home, ".local", "bin", "agy")
	older, err := os.ReadFile(agyProgram)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range realUpdateCases {
		u.toNewest(c.agent, c.op, c.method)
	}

	if err := os.WriteFile(agyProgram, older, 0o755); err != nil {
		t.Fatal(err)
	}
	u.app.mgr.reconcile(u.ctx)
	put := u.installation("agy").GetVersion()
	acp := u.installation("agy-acp")
	if acp.GetMethod() != apppb.InstallMethod_INSTALL_METHOD_NATIVE || !acp.GetUpdatable() {
		t.Fatalf("agy-acp: found as %v, updatable %v", acp.GetMethod(), acp.GetUpdatable())
	}
	const op = "eeeeeeeeeeeeeeeeeeeeeeeeea"
	u.update("agy-acp", op)
	if argv := u.planned(op); len(argv) == 0 || argv[0] != acp.GetPath() {
		t.Fatalf("agy-acp: update ran %q, not %s", argv, acp.GetPath())
	}
	now := u.installation("agy").GetVersion()
	t.Logf("agy-acp: %s put back at %q, updated to %q", acp.GetPath(), put, now)
	if now == put {
		t.Fatalf("agy-acp: the program stays %q", now)
	}
}

// Run in a home holding only pi's managed install, an older release put
// there by pi's own installer: it is found as pi's native method and
// updated by its own "pi update".
func TestRealPiManagedInstallUpdatesItself(t *testing.T) {
	u := newRealUpdates(t)
	u.toNewest("pi", "fffffffffffffffffffffffffa", apppb.InstallMethod_INSTALL_METHOD_NATIVE)
}
