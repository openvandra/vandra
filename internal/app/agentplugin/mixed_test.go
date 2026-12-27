package agentplugin

import (
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// earlierProcesses is what processes are listed in by a release that does
// not know of the wakeups of each.
func earlierProcesses(t *testing.T) *dynamicpb.Message {
	t.Helper()
	file := protodesc.ToFileDescriptorProto(apppb.File_vandra_app_v1_agent_plugin_proto)
	for _, m := range file.MessageType {
		if m.GetName() == "PluginProcess" {
			m.Field = m.Field[:6]
		}
	}
	earlier, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return dynamicpb.NewMessage(earlier.Messages().ByName("PluginProcesses"))
}

// overTheWire has to read from as a Node reads a plugin's answer.
func overTheWire(t *testing.T, from, to proto.Message) {
	t.Helper()
	b, err := protojson.Marshal(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, to); err != nil {
		t.Fatal(err)
	}
}

func wakingProcess() *apppb.PluginProcesses {
	return &apppb.PluginProcesses{Processes: []*apppb.PluginProcess{{Id: "s1", Pid: 7, Provider: proto.String("p"), Tasks: true, Wakes: "cron 4 3 * * *"}}}
}

// An earlier Node takes what it knows of a plugin that lists wakeups.
func TestAnEarlierNodeReadsAPluginThatListsWakeups(t *testing.T) {
	sent := wakingProcess()
	sent.Processes[0].Wakeups = []*apppb.ScheduledWakeup{{Schedule: "4 3 * * *", DueMs: 9}}
	sent.Processes[0].MoreWakeups = 2
	node := earlierProcesses(t)
	overTheWire(t, sent, node)
	got := &apppb.PluginProcesses{}
	overTheWire(t, node, got)
	if !proto.Equal(got, wakingProcess()) {
		t.Fatalf("took %v", got)
	}
}

// A plugin of an earlier release says that a process has wakeups, and does
// not list them.
func TestAnEarlierPluginListsNoWakeups(t *testing.T) {
	plugin := earlierProcesses(t)
	overTheWire(t, wakingProcess(), plugin)
	if plugin.Get(plugin.Descriptor().Fields().ByName("processes")).List().Len() != 1 {
		t.Fatal("lists no process")
	}
	got := &apppb.PluginProcesses{}
	overTheWire(t, plugin, got)
	if p := got.GetProcesses()[0]; p.GetWakes() == "" || len(p.GetWakeups()) != 0 || p.GetMoreWakeups() != 0 {
		t.Fatalf("read as %v", p)
	}
}

func TestSessionModelChoiceOverTheWire(t *testing.T) {
	for _, ref := range []app.SessionRef{{CustomModel: true}, {ResetEffort: true}, {}} {
		wire := &apppb.PluginSessionRef{}
		overTheWire(t, sessionOut(ref), wire)
		got := sessionIn(wire)
		if got.CustomModel != ref.CustomModel || got.ResetEffort != ref.ResetEffort {
			t.Errorf("custom=%v reset=%v, want %v/%v", got.CustomModel, got.ResetEffort, ref.CustomModel, ref.ResetEffort)
		}
	}
}

func TestEarlierPluginLeavesEffortResetPending(t *testing.T) {
	result := &apppb.PluginTurnResult{}
	overTheWire(t, &apppb.PluginEmpty{}, result)
	if result.GetEffortReset() {
		t.Fatal("an empty turn reply acknowledged an effort reset")
	}
	overTheWire(t, &apppb.PluginTurnResult{EffortReset: true}, &apppb.PluginEmpty{})
}
