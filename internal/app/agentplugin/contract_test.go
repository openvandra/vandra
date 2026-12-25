package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var update = flag.Bool("update", false, "record the agent plugin protocol as it now is")

// What plugins built elsewhere rely on is recorded in testdata: a change
// to it is made knowingly, or not at all.
func TestTheProtocolIsAsRecorded(t *testing.T) {
	var got []string
	got = append(got, fmt.Sprintf("protocol %d", Protocol), fmt.Sprintf("line-limit %d", maxLine), fmt.Sprintf("window %d", maxWindow))
	for _, c := range capabilities {
		got = append(got, "capability "+c)
	}
	for _, k := range kinds {
		got = append(got, "error-kind "+k.kind)
	}
	got = append(got, messages(apppb.File_vandra_app_v1_agent_plugin_proto)...)
	got = append(got, nodeCalls(t)...)
	got = append(got, pluginCalls(t)...)
	slices.Sort(got)
	got = slices.Compact(got)

	path := filepath.Join("testdata", "protocol.txt")
	if *update {
		if err := os.WriteFile(path, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")), "\n")
	var gone, added []string
	for _, l := range want {
		if !slices.Contains(got, l) {
			gone = append(gone, "- "+l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			added = append(added, "+ "+l)
		}
	}
	if len(gone) > 0 {
		t.Errorf("plugins already built may rely on what is gone or changed; if it is meant, change examples/agent-plugin with it, consider Protocol, and record it with -update:\n%s", strings.Join(gone, "\n"))
	}
	if len(added) > 0 {
		t.Errorf("new in the protocol; describe it in agent_plugin.proto and record it with -update:\n%s", strings.Join(added, "\n"))
	}
}

// messages are the fields of file's messages, and of all they are made of,
// with what names each in JSON and in binary.
func messages(file protoreflect.FileDescriptor) []string {
	var out []string
	seen := map[protoreflect.FullName]bool{}
	var message func(protoreflect.MessageDescriptor)
	enum := func(e protoreflect.EnumDescriptor) {
		if seen[e.FullName()] {
			return
		}
		seen[e.FullName()] = true
		for i := range e.Values().Len() {
			v := e.Values().Get(i)
			out = append(out, fmt.Sprintf("enum %s %s = %d", e.Name(), v.Name(), v.Number()))
		}
	}
	message = func(m protoreflect.MessageDescriptor) {
		if seen[m.FullName()] {
			return
		}
		seen[m.FullName()] = true
		out = append(out, fmt.Sprintf("message %s", m.Name()))
		for i := range m.Fields().Len() {
			f := m.Fields().Get(i)
			kind := f.Kind().String()
			switch {
			case f.Message() != nil:
				kind = string(f.Message().Name())
				message(f.Message())
			case f.Enum() != nil:
				kind = string(f.Enum().Name())
				enum(f.Enum())
			}
			line := fmt.Sprintf("message %s.%s = %d %s %s", m.Name(), f.JSONName(), f.Number(), f.Cardinality(), kind)
			if o := f.ContainingOneof(); o != nil && !o.IsSynthetic() {
				line += " oneof " + string(o.Name())
			}
			out = append(out, line)
		}
	}
	for i := range file.Messages().Len() {
		message(file.Messages().Get(i))
	}
	return out
}

// wire is a conversation whose far side takes every call and records its
// method and params.
type wire struct {
	mu    sync.Mutex
	calls []string
}

func (w *wire) join(t *testing.T, near handler) *conn {
	t.Helper()
	ar, bw := io.Pipe()
	br, aw := io.Pipe()
	a := newConn(ar, aw, near)
	b := newConn(br, bw, func(_ context.Context, method string, params json.RawMessage) (proto.Message, error) {
		var given map[string]json.RawMessage
		if err := json.Unmarshal(params, &given); err != nil {
			return nil, err
		}
		names := make([]string, 0, len(given))
		for n := range given {
			names = append(names, n)
		}
		slices.Sort(names)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.calls = append(w.calls, strings.TrimSpace(method+" "+strings.Join(names, " ")))
		return nil, nil
	})
	go func() { _ = a.run() }()
	go func() { _ = b.run() }()
	t.Cleanup(func() { _ = aw.Close(); _ = bw.Close() })
	return a
}

func (w *wire) lines(prefix string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, len(w.calls))
	for i, c := range w.calls {
		out[i] = prefix + " " + c
	}
	return out
}

// nodeCalls are the methods the Node calls, with the params it gives.
func nodeCalls(t *testing.T) []string {
	var w wire
	p := &Plugin{name: "test"}
	p.c = w.join(t, p.handle)
	p.info = &apppb.PluginInfo{Protocol: Protocol, Capabilities: capabilities}
	ctx := t.Context()
	s, out := app.SessionRef{ID: "s"}, &recorded{}
	r := app.LineRange{Path: "p", To: 1}

	_ = p.Turn(ctx, s, app.Prompt{Text: "hi"}, out)
	p.Transcript(s)
	_, _ = p.ReadLines(r, true, nil)
	_ = p.StreamLines(ctx, r, true, nil, func([]app.LineRead) error { return nil })
	_, _ = p.History(ctx, 1)
	_ = p.c.call(ctx, "detach", &apppb.PluginEmpty{}, nil)
	p.TerminalTitle(ctx, 1, "c")
	_, _ = p.Models(ctx)
	_ = p.DiscoverModels(ctx)
	_, _ = p.Commands(ctx)
	_, _, _ = p.Account(ctx)
	_ = p.Steer(ctx, s, app.Prompt{Text: "hi"})
	_ = p.CompactWithInstructions(ctx, s, out, "short")
	_, _ = p.Ledger(ctx)
	_, _ = p.ContextWindows(ctx, []*apppb.PluginContextWindow{{}})
	_ = p.Reattach(ctx, s, out)
	_, _, _ = p.Subagent(ctx, s, "c")
	_, _ = p.SubagentState(ctx, s, "c")
	_, _ = p.SubagentModel(ctx, s, "c")
	_ = p.Serve(ctx, app.BridgeCaller{Node: "n"}, &app.Provider{ID: "p"}, &apppb.BridgeTurn{}, func(*apppb.BridgeEvent) error { return nil })
	_ = p.Release(ctx, "s", true)
	_ = p.SetPermission(ctx, s)
	p.Installed()
	_, _ = p.Elsewhere(ctx)
	_ = p.TakeOver(ctx, "n")
	_, _ = p.Live(ctx)
	p.Awake(s)
	p.Dormant(ctx, s)
	_ = p.FollowWoken(ctx, s, out)
	p.Woken(func(string) {})
	p.PruneAround(func(string) (bool, bool) { return false, false })
	p.Settles(func(string) {})
	_, _ = p.Processes(ctx)
	_, _, _ = p.CommandOutput(ctx, s, "t", 1, 1)
	_ = p.StopCommand(ctx, s, "t", "r")
	_, _ = p.CommandPorts(ctx, s, []string{"t"})
	_, _, _ = p.SignIn(ctx, func(app.SignInChallenge) error { return nil })
	_ = p.StopResting(ctx)
	_ = p.StopForArchive(ctx, s)
	_ = p.CheckWakes(ctx, s)
	_ = p.StopSession(ctx, s)
	_ = p.StartSession(ctx, s)
	_, _ = p.PlanLimits(ctx, true)
	_ = p.PrepareRewind(s)
	_ = p.CheckFork(s)
	_, _ = p.Held(ctx, s)
	_, _ = p.AccountProbe(ctx, "p", true)
	_, _ = p.AccountSignIn(ctx, "p", "e", nil)
	_ = p.AccountDelete(ctx, "p")
	return w.lines("node-calls")
}

// pluginCalls are the methods a plugin calls of the Node, with their params
// where a turn calls them.
func pluginCalls(t *testing.T) []string {
	var w wire
	o := &output{c: w.join(t, nil), out: "1"}
	ctx := t.Context()
	_ = o.Live(app.Live{Item: &apppb.Item{Id: "i"}, Replaces: "j"})
	_, _ = o.Ask(ctx, &apppb.Request{Id: "r"})
	_ = o.Bind("n")
	_ = o.BindTurn("n")
	_ = o.Receipt("r")
	_ = o.Applied()
	_ = o.Moved("l")
	_ = o.Commands([]*apppb.Command{{}})
	_ = o.Account(&apppb.AgentAccount{}, &apppb.AgentRestrictions{})
	_ = o.Limits([]*apppb.LimitWindow{{}})
	_, _ = o.Call(ctx, "tool", json.RawMessage("{}"))
	lines := w.lines("plugin-calls")
	// The rest are those the Node knows of the names given.
	p := &Plugin{name: "test"}
	known := func(method string, err error) {
		if !errors.Is(err, errNotFound) {
			lines = append(lines, "plugin-calls "+method)
		}
	}
	_, err := p.output(ctx, &opened{out: &recorded{}}, "output/alive", nil)
	known("output/alive", err)
	for _, m := range []string{"output/sign-in", "output/account-sign-in", "output/bridge", "output/bridge-limits", "woke", "settled", "prune/tasked"} {
		_, err := p.handle(ctx, m, nil)
		known(m, err)
	}
	return lines
}
