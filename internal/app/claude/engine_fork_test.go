package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestChangedRequestPreservesPendingTool(t *testing.T) {
	a := newEngine(t)
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{Conversation: "resend", Tools: echoTool, Items: []*apppb.BridgeItem{user("use the tool")}}
	first := serve(t, a, turn)
	if len(first.calls) != 1 {
		t.Fatal("missing first tool call")
	}
	turn.Items = append(turn.Items, assistant(first.text), call(first.calls[0]), result(first.calls[0].Id, "one"))
	reply := serve(t, a, turn)
	turn.Items = append(turn.Items, assistant(reply.text), user("use the tool again"))
	next := serve(t, a, turn)
	if len(next.calls) != 1 {
		t.Fatal("missing second tool call")
	}
	group := bridgeconv.Group(callerA.Node, callerA.Session, providerKey(nil)+"\x00"+a.nativeIdentity(), turn)
	var parent *run
	a.bridgeRuns().Peek(group, func(r *run, _ string, _ bool) bool { parent = r; return true })
	if parent == nil {
		t.Fatal("missing live run")
	}
	for _, change := range []string{"assistant", "arguments"} {
		altered := proto.CloneOf(turn)
		if change == "assistant" {
			altered.Items[1] = assistant("different")
		} else {
			altered.Items[2].GetCall().Arguments = `{"say":"different"}`
		}
		if k := a.branch(group, "", bridgeconv.Settings(altered), altered); k != nil || !parent.Alive() {
			t.Fatalf("lost waiting run after %s changed", change)
		}
	}
	turn.Items = append(turn.Items, assistant(next.text), call(next.calls[0]), result(next.calls[0].Id, "two"))
	if got := serve(t, a, turn); got.text != "got two" || !parent.Alive() {
		t.Fatalf("original run did not receive result: %+v", got)
	}
}

func TestKeptPrefixScopeAndToolGrowth(t *testing.T) {
	a := newKeptTestAgent(t)
	first := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first")}}
	next := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("second")}}
	settings := bridgeconv.Settings(first)
	r, _ := registerSyntheticKeptRun(t, a, "group", settings, first, next, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, []byte("one\n"), []byte("two\n"))
	r.kept.GrantID = "first"
	if f := a.fork("group", "another", settings, next); f != nil {
		t.Fatal("fork reused a different grant")
	}
	if k := a.branch("group", "another", settings, next); k != nil {
		t.Fatal("branch reused a different grant")
	}
	r.settings = bridgeconv.Settings(&apppb.BridgeTurn{Tools: echoTool})
	if k := a.branch("group", "first", settings, next); k != nil {
		t.Fatal("outdated tool settings took the run back")
	}
	if !a.bridgeRuns().Peek("group", func(live *run, _ string, _ bool) bool { return live == r }) {
		t.Fatal("lost main run")
	}
}

func TestNativeForkSeedAndCleanup(t *testing.T) {
	a := newEngine(t)
	a.Vault = t.TempDir()
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	first := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first")}}
	next := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("side")}}
	settings := bridgeconv.Settings(first)
	a.sweepEngine(a.keptRoot)
	parent, _ := registerSyntheticKeptRun(t, a, "group", settings, first, nil, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, []byte("synthetic"), nil)
	id := parent.kept.ID
	tool := map[string]any{"type": "tool_use", "input": map[string]string{"sessionId": id}}
	prefix, err := json.Marshal(map[string]any{"sessionId": id, "message": map[string]any{"content": []any{tool}}})
	if err != nil {
		t.Fatal(err)
	}
	prefix = append(prefix, '\n')
	data := bytes.Clone(prefix)
	a.mu.Lock()
	a.keptRefs[id]++
	a.mu.Unlock()
	fork := &sideFork{keptID: id, work: parent.work, project: parent.project, state: parent.conv.State(), data: data}
	child, _, err := a.launchRun(t.Context(), nil, next, "claude-fake", "synthetic", settings, a.keptRoot, nil, nil, fork)
	if err != nil {
		t.Fatal(err)
	}
	defer child.close()
	if fork.data != nil || slices.ContainsFunc(data, func(b byte) bool { return b != 0 }) {
		t.Fatal("fork retained plaintext in memory")
	}
	if got, err := os.ReadFile(child.forkSeed()); err != nil || !bytes.Equal(got, prefix) {
		t.Fatalf("changed fork seed or nested session ID: %q, %v", got, err)
	}
	if err := a.exportNative(t.Context(), child, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, func(*apppb.BridgeEvent) error { t.Fatal("published fork"); return nil }); err != nil {
		t.Fatal(err)
	}
	child.close()
	for _, path := range []string{child.forkSeed(), filepath.Join(child.project, child.claude+".jsonl")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("fork file survived close: %v", err)
		}
	}
	if files, err := filepath.Glob(filepath.Join(a.Vault, "sealed", "*", "*.seal")); err != nil || len(files) != 0 {
		t.Fatal("fork reached vault")
	}
}

func TestStartupRemovesAbandonedFork(t *testing.T) {
	a := newKeptTestAgent(t)
	dir := filepath.Join(a.keptStore().dir(newID()), "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".seed.jsonl", ".jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, newID()+suffix), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	next := &Agent{Projects: a.Projects, Engine: a.Engine}
	defer next.Close()
	if err := next.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("abandoned fork survived startup: %v", err)
	}
}
