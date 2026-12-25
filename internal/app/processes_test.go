package app

import (
	"context"
	"os"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A row is written as a process comes, changes by more than a little or
// starts anew, and deleted as it goes; memory moving a little writes
// nothing.
func TestProcessRowsChangeOnlyByMoreThanALittle(t *testing.T) {
	const mib = 1 << 20
	shown := map[string]*apppb.AgentProcess{
		"steady": {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"grown":  {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"anew":   {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
		"gone":   {RssBytes: 400 * mib, StartedMs: 1, Processes: 3},
	}
	now := map[string]*apppb.AgentProcess{
		"steady": {RssBytes: 410 * mib, StartedMs: 1, Processes: 3},
		"grown":  {RssBytes: 430 * mib, StartedMs: 1, Processes: 3},
		"anew":   {RssBytes: 400 * mib, StartedMs: 2, Processes: 3},
		"new":    {RssBytes: 100 * mib, StartedMs: 3, Processes: 1},
	}
	set, gone := processChanges(shown, now)
	if len(set) != 3 || set["grown"] == nil || set["anew"] == nil || set["new"] == nil {
		t.Fatalf("wrote %v", set)
	}
	if len(gone) != 1 || gone[0] != "gone" {
		t.Fatalf("deleted %v", gone)
	}
}

func TestProcessPublishesPortChangesWithSteadyMemory(t *testing.T) {
	steady := map[string]*apppb.AgentProcess{"one": {Processes: 2}}
	served := map[string]*apppb.AgentProcess{"one": {Processes: 2, CommandPorts: []*apppb.CommandPort{{Task: "web", Port: 8080}}}}
	if set, _ := processChanges(steady, served); len(set) != 1 {
		t.Fatal("listener did not appear")
	}
	if set, _ := processChanges(served, steady); len(set) != 1 {
		t.Fatal("listener did not clear")
	}
}

func TestProcessPublishesProviderKnownEvenWhenEmpty(t *testing.T) {
	unknown := map[string]*apppb.AgentProcess{"one": {Processes: 1}}
	own := map[string]*apppb.AgentProcess{"one": {Processes: 1, Provider: proto.String("")}}
	if set, _ := processChanges(unknown, own); len(set) != 1 {
		t.Fatal("empty known provider did not publish")
	}
	if set, _ := processChanges(own, unknown); len(set) != 1 {
		t.Fatal("cleared known provider did not publish")
	}
}

func TestCommandPortsRejectUnrelatedOrInvalidReports(t *testing.T) {
	tasks := []string{"web"}
	for _, bad := range [][]*apppb.CommandPort{
		{{Task: "web", Port: 8080}, {Task: "other", Port: 9090}},
		{{Task: "web", Port: 65536}}, {{Task: "web"}}, make([]*apppb.CommandPort, maxCommandPorts+1),
	} {
		if got := commandPortsFor(tasks, bad); len(got) != 0 {
			t.Fatalf("unexpected listeners %v", got)
		}
	}
	got := commandPortsFor(tasks, []*apppb.CommandPort{{Task: "web", Port: 9000}, {Task: "web", Port: 8000}, {Task: "web", Port: 9000}})
	if len(got) != 2 || got[0].Port != 8000 || got[1].Port != 9000 {
		t.Fatalf("unexpected listeners %v", got)
	}
}

type listeningGate struct{ *gate }

func (listeningGate) Processes(context.Context) (map[string]Process, error) {
	return map[string]Process{sid: {Pid: os.Getpid()}}, nil
}

func (listeningGate) Project([]byte) ([]*apppb.Item, error) {
	return []*apppb.Item{
		callItem("call", apppb.ToolKind_TOOL_KIND_EXECUTE), resultItem("call", "web", 1),
		callItem("delegate", apppb.ToolKind_TOOL_KIND_DELEGATE), resultItem("delegate", "child", 2),
	}, nil
}

func (listeningGate) CommandPorts(_ context.Context, s SessionRef, tasks []string) ([]*apppb.CommandPort, error) {
	if s.ID != sid || len(tasks) != 1 || tasks[0] != "web" {
		return nil, nil
	}
	return []*apppb.CommandPort{{Task: "web", Port: 8080}}, nil
}

func TestProcessFeedReportsOnlyBackgroundShellPorts(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return listeningGate{g} })
	create(f)
	if err := f.agent.write(SessionRef{ID: sid}, "agent", "a", "start"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.transcripts.warm(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	f.app.pokeProcesses()
	f.eventually("process port", func() bool {
		var p apppb.AgentProcess
		if err := proto.Unmarshal(f.rows(processesName)[sid], &p); err != nil {
			t.Fatal(err)
		}
		return len(p.CommandPorts) == 1 && p.CommandPorts[0].GetTask() == "web" && p.CommandPorts[0].GetPort() == 8080
	})
}
