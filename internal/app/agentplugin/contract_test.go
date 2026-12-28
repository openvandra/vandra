package agentplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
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
	got = append(got, errorForms(t)...)
	got = append(got, processCalls(t)...)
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

// errorForms are errors as they are answered, one of each code and shape.
func errorForms(t *testing.T) []string {
	var out []string
	for _, err := range []error{errNotFound, invalid(errors.New("e")), errors.New("e"), context.Canceled, errors.Join(app.ErrOAuthExpired, app.ErrSignedOut)} {
		e := toWire(err)
		e.Message = "m"
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, "error "+string(b))
	}
	return out
}

// wire is a conversation that records what each side writes: the members
// of each message, and the methods with the params given.
type wire struct {
	near, far heard
	// started is told of each turn that waits to be given up.
	started chan struct{}
}

type heard struct {
	w io.Writer

	mu    sync.Mutex
	lines []string // each "frame …" or "call …"
}

func (h *heard) Write(b []byte) (int, error) {
	frame, call := said(b)
	h.mu.Lock()
	h.lines = append(h.lines, frame)
	if call != "" {
		h.lines = append(h.lines, "call "+call)
	}
	h.mu.Unlock()
	return h.w.Write(b)
}

// said is a message's members, and its method with the params it gives.
func said(line []byte) (frame, call string) {
	names := func(b []byte) []string {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		return slices.Sorted(maps.Keys(m))
	}
	var m message
	_ = json.Unmarshal(line, &m)
	return "frame " + strings.Join(names(line), " "), strings.TrimSpace(m.Method + " " + strings.Join(names(m.Params), " "))
}

func (h *heard) calls(as string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := slices.Clone(h.lines)
	for i, l := range out {
		if c, ok := strings.CutPrefix(l, "call "); ok {
			out[i] = as + " " + c
		}
	}
	return out
}

func (w *wire) join(t *testing.T, near handler) *conn {
	t.Helper()
	ar, bw := io.Pipe()
	br, aw := io.Pipe()
	w.started = make(chan struct{})
	w.near.w, w.far.w = aw, bw
	a := newConn(ar, &w.near, near)
	var b *conn
	b = newConn(br, &w.far, func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		switch {
		case method == "turn" && strings.Contains(string(params), `"wait"`):
			w.started <- struct{}{}
			<-ctx.Done()
			return nil, context.Cause(ctx)
		case method == "stream":
			line, err := proto.Marshal(&apppb.PluginLinesRead{Lines: []*apppb.PluginLineRead{{Size: 1}}})
			if err != nil {
				return nil, err
			}
			return nil, b.send(ctx, 1, func() (*apppb.PluginChunk, error) {
				if line == nil {
					return nil, nil
				}
				ch := &apppb.PluginChunk{Read: line}
				line = nil
				return ch, nil
			})
		}
		return nil, nil
	})
	go func() { _ = a.run() }()
	go func() { _ = b.run() }()
	t.Cleanup(func() { _ = aw.Close(); _ = bw.Close() })
	return a
}

// processCalls are the calls of a plugin's own process: those it is started
// and let go of with.
func processCalls(t *testing.T) []string {
	dir := t.TempDir()
	p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{
		ExtraEnv: []string{asPlugin + "=listening"}, Dir: dir, LegacyIDs: []string{"l"}, Program: "p", Path: []string{"d"}, Version: "v",
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Detach()
	b, err := os.ReadFile(filepath.Join(dir, "heard"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range bytes.Lines(b) {
		frame, call := said(line)
		out = append(out, frame, "node-calls "+call)
	}
	return out
}

// serveListening answers every call, and keeps what it was sent.
func serveListening() int {
	c := newConn(os.Stdin, os.Stdout, nil)
	var kept *os.File
	for {
		line, err := c.readLine()
		if err != nil {
			return 0
		}
		var m message
		if json.Unmarshal(line, &m) != nil || m.ID == nil {
			return 1
		}
		var answer proto.Message
		if kept == nil {
			var in apppb.PluginInitialize
			if decode(m.Params, &in) != nil {
				return 1
			}
			if kept, err = os.Create(filepath.Join(in.GetDir(), "heard")); err != nil {
				return 1
			}
			answer = &apppb.PluginInfo{Protocol: Protocol}
		}
		if _, err := kept.Write(append(line, '\n')); err != nil {
			return 1
		}
		c.reply(*m.ID, answer, nil)
	}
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
	if err := p.StreamLines(ctx, r, true, nil, func([]app.LineRead) error { return nil }); err != nil {
		t.Fatal(err)
	}
	_, _ = p.History(ctx, 1)
	// Given up, by a person and as the Node restarts.
	for _, why := range []error{context.Canceled, app.ErrDetached} {
		turn, stop := context.WithCancelCause(ctx)
		go func() { <-w.started; stop(why) }()
		_ = p.Turn(turn, s, app.Prompt{Text: "wait"}, out)
	}
	_, _ = p.Project([]byte("l"))
	p.TerminalTitle(ctx, 1, "c")
	_, _ = p.Models(ctx)
	_ = p.DiscoverModels(ctx)
	_, _ = p.AccountModels(ctx, "p")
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
	_, _ = p.AccountPlanLimits(ctx, &app.Provider{ID: "p"}, true)
	_ = p.PrepareRewind(s)
	_ = p.CheckFork(s)
	_, _ = p.Held(ctx, s)
	_, _ = p.AccountProbe(ctx, "p", true)
	_, _ = p.AccountSignIn(ctx, "p", "e", nil)
	_ = p.AccountDelete(ctx, "p")
	_ = p.AccountTransfer(ctx, "n", "a", "b")
	_ = p.AccountTransferFinish(ctx, "n", "a", "b", true)
	if term, err := p.OpenTerminal(ctx, s, app.TerminalOpenOptions{
		Cols:    80,
		Rows:    24,
		History: 100,
		Resumed: true,
		Display: app.TerminalDisplay{FG: "#ffffff", BG: "#000000", Cursor: "#ffffff", CellWidth: 8, CellHeight: 16},
	}); err == nil {
		_ = term.Stream(ctx, func(app.TerminalScreen) error { return nil })
		_ = term.Write(ctx, []byte("hi"), false)
		_ = term.Write(ctx, []byte("\x1b[?1;2c"), true)
		_ = term.Resize(ctx, 100, 30, true)
		_ = term.Focus(ctx, true)
		_ = term.UpdateFacts(ctx, app.TerminalFacts{
			Display: app.TerminalDisplay{FG: "#ffffff", BG: "#000000", Cursor: "#ffffff", CellWidth: 8, CellHeight: 16},
			Cols:    100,
			Rows:    30,
		})
		_ = term.PutFile(ctx, app.File{Path: "/tmp/shot.png", Name: "shot.png", MediaType: "image/png", Size: 4})
		_ = term.ReleaseSize(ctx)
		_ = term.Stop(ctx)
		_ = term.Close()
	}
	if term, err := p.OpenTerminal(ctx, s, app.TerminalOpenOptions{Cols: 80, Rows: 24, Observe: true}); err == nil {
		_ = term.Stream(ctx, func(app.TerminalScreen) error { return nil })
		_ = term.Close()
	}
	return append(w.near.calls("node-calls"), w.far.calls("plugin-calls")...)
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
	lines := w.near.calls("plugin-calls")
	// The rest are those the Node knows of the names given.
	p := &Plugin{name: "test"}
	known := func(method string, err error) {
		if !errors.Is(err, errNotFound) {
			lines = append(lines, "plugin-calls "+method)
		}
	}
	_, err := p.output(ctx, &opened{out: &recorded{}}, "output/alive", nil)
	known("output/alive", err)
	for _, m := range []string{"output/sign-in", "output/account-sign-in", "output/bridge", "output/bridge-limits", "output/terminal", "woke", "settled", "prune/tasked"} {
		_, err := p.handle(ctx, m, nil)
		known(m, err)
	}
	return lines
}
