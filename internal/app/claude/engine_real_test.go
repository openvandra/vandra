//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealEngineExcludesHostConfiguration(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	marker := filepath.Join(home, "hook-ran")
	for path, text := range map[string]string{
		"CLAUDE.md":             "HOST_ONLY_global_instructions",
		"rules/host.md":         "HOST_ONLY_rule",
		"skills/host/SKILL.md":  "---\nname: host\ndescription: HOST_ONLY_skill\n---\nHOST_ONLY_body",
		"agents/host.md":        "---\nname: host\ndescription: HOST_ONLY_agent\n---\nHOST_ONLY_body",
		"output-styles/host.md": "---\nname: host\ndescription: HOST_ONLY_style\n---\nHOST_ONLY_body",
		"settings.json":         `{"outputStyle":"host","env":{"HOST_ONLY_SETTING":"yes"},"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch ` + marker + `"}]}]}}`,
	} {
		path = filepath.Join(config, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("BRIDGE_RESPONSE_SENTINEL")}}
	})
	realEnv(t, home, config, model.URL())
	a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}
	t.Cleanup(a.Close)
	turn := &apppb.BridgeTurn{System: "BRIDGE_SYSTEM_SENTINEL", Model: "claude-fake", Items: []*apppb.BridgeItem{user("BRIDGE_PROMPT_SENTINEL")}}
	stopScan := make(chan struct{})
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				scanShared(t, home, config, a.Engine)
			case <-stopScan:
				return
			}
		}
	}()
	defer func() { close(stopScan); <-scanned }()
	got := serve(t, a, turn)
	scanShared(t, home, config, a.Engine)
	if got.text != "BRIDGE_RESPONSE_SENTINEL" {
		t.Fatalf("answer: %+v", got)
	}
	requests := model.Requests()
	if len(requests) == 0 {
		t.Fatal("no model request")
	}
	for _, req := range requests {
		if bytes.Contains(req.Body, []byte("HOST_ONLY")) {
			t.Fatalf("host config reached model: %s", req.Body)
		}
		if !strings.Contains(req.System, turn.System) {
			t.Fatal("caller instructions lost")
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("host hook ran")
	}
	if past, err := a.History(context.Background(), 10); err != nil || len(past) != 0 {
		t.Fatalf("history: %v, %v", past, err)
	}
	if err := a.Release(context.Background(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	assertNoNativeFiles(t, a)

	folders, err := os.ReadDir(a.Projects)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	scanShared(t, home, config, a.Engine)
	if len(folders) != 0 {
		t.Fatalf("engine projects retained: %v", folders)
	}
}

// callerB is another session of callerA's Node.
var callerB = app.BridgeCaller{Node: "node-a", Session: "session-b"}

// sameRequest tells whether a and b had the model read the same, byte for
// byte: all but the request's metadata, which names its session.
func sameRequest(a, b fakemodel.AnthropicRequest) bool {
	strip := func(body []byte) []byte {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(body, &m)
		delete(m, "metadata")
		out, _ := json.Marshal(m)
		return out
	}
	return bytes.Equal(strip(a.Body), strip(b.Body))
}

func thinking(text, signature string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Thinking{Thinking: &apppb.BridgeThinking{Text: text, Signature: signature}}}
}

// requestsWith are the model's requests that read marker.
func requestsWith(model *fakemodel.Anthropic, marker string) []fakemodel.AnthropicRequest {
	var got []fakemodel.AnthropicRequest
	for _, r := range model.Requests() {
		if bytes.Contains(r.Body, []byte(marker)) {
			got = append(got, r)
		}
	}
	return got
}

// A conversation goes on in its run, each request reading what the one
// before read; a run started anew (the engine having restarted, or on
// another engine of the same caller) is given the conversation from the
// request alone, and has the model read what a run that went on all along
// would have, byte for byte: images, thinking and tool calls too.
func TestRealEngineGoesOnAndStartsAnewAlike(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "use the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("plan"), fakemodel.Text("calling"), fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	turn := func(e *Agent, items []*apppb.BridgeItem) answer {
		return serve(t, e, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items, Tools: echoTool})
	}
	pixel := &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}
	items := []*apppb.BridgeItem{user("GOES_ON look"), {Kind: &apppb.BridgeItem_Image{Image: pixel}}}
	turn(a, items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("please use the tool"))
	called := turn(a, items)
	c := called.calls[0]
	items = append(items, thinking("plan", "sig"), assistant("calling"), call(c), result(c.GetId(), "echoed"))
	turn(a, items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("and now"))
	turn(a, items)
	live := requestsWith(model, "GOES_ON")
	if len(live) != 4 {
		t.Fatalf("%d requests", len(live))
	}
	reads := modelReads(t, model, "GOES_ON")
	for i := 1; i < len(reads); i++ {
		if !goesOn(reads[i-1], reads[i], len(reads[i-1].messages)) {
			t.Fatalf("request %d does not go on:\n%q\n%q", i, reads[i-1].messages, reads[i].messages)
		}
	}
	// The engine restarts: each request of the conversation, started anew,
	// has the model read what it read going on.
	a.closeAllRuns()
	for i, again := range []int{1, 3} {
		r := &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
		history := map[int][]*apppb.BridgeItem{1: items[:5], 3: items}[again]
		turn(r, history)
		r.Close()
		got := requestsWith(model, "GOES_ON")
		if !sameRequest(got[len(got)-1], live[again]) {
			t.Fatalf("restart %d: request %d read otherwise:\n%s\n%s", i, again, live[again].Body, got[len(got)-1].Body)
		}
	}
	// Even on a different host the model reads the same prefix.
	b := newRealEngine(t, model.URL())
	turn(b, items)
	got := requestsWith(model, "GOES_ON")
	other := got[len(got)-1]
	if !sameRequest(other, live[3]) {
		t.Fatal("another engine changed the request")
	}
}

// A request the requester gave up on while the model answered, retried,
// has the model read the same; so does one that ends on tool results, up
// to them, Claude Code then asked on from there.
func TestRealEngineRetriesReadAlike(t *testing.T) {
	hold := make(chan struct{})
	asked := make(chan struct{}, 8)
	held := 0
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if strings.Contains(r.LastUserText(), "slow") && held == 0 {
			held++
			asked <- struct{}{}
			<-hold
		}
		if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "use the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("calling"), fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	defer close(hold)
	a := newRealEngine(t, model.URL())
	serve(t, a, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fable-5-2[1m]", Tools: echoTool, Items: []*apppb.BridgeItem{user("RETRIED first")}})
	turn := &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fable-5-2[1m]", Tools: echoTool, Items: []*apppb.BridgeItem{
		user("RETRIED first"), assistant("ok"), user("slow, please"),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, callerA, nil, turn, func(*apppb.BridgeEvent) error { return nil }) }()
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Fatal("the model was not asked")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("the request given up on was answered")
	}
	if got := serve(t, a, turn); got.text != "ok" {
		t.Fatalf("the retried request: %+v", got)
	}
	reqs := requestsWith(model, "RETRIED")
	if len(reqs) != 3 || !sameRequest(reqs[1], reqs[2]) {
		t.Fatalf("the retried request read otherwise: %d requests", len(reqs))
	}

	// Ending on tool results: up to them, as the run that called went on.
	items := []*apppb.BridgeItem{user("RESULTS please use the tool")}
	called := serveAs(t, a, callerB, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fable-5-2[1m]", Tools: echoTool, Items: items})
	c := called.calls[0]
	items = append(items, assistant("calling"), call(c), result(c.GetId(), "echoed"))
	results := &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fable-5-2[1m]", Tools: echoTool, Items: items}
	serveAs(t, a, callerB, results)
	a.closeAllRuns()
	r := &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	defer r.Close()
	if got := serveAs(t, r, callerB, results); got.text != "ok" {
		t.Fatalf("results told anew: %+v", got)
	}
	reads := modelReads(t, model, "RESULTS")
	if len(reads) != 3 || !goesOn(reads[1], reads[2], len(reads[1].messages)) {
		t.Fatalf("the results' request did not read what it read before:\n%q", reads)
	}
}

// A side request of the conversation that does not go on from its run,
// as a compaction carrying the conversation, runs beside it: the main run
// goes on undisturbed, and the side request reads what the main one read
// up to where it parts from it.
func TestRealEngineRunsASideRequestBesideTheMain(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("answer to " + r.LastUserText())}}
	})
	a := newRealEngine(t, model.URL())
	turn := func(items []*apppb.BridgeItem) answer {
		return serve(t, a, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: items})
	}
	main := []*apppb.BridgeItem{user("SIDE main task")}
	one := turn(main)
	main = append(main, assistant(one.text), user("next"))
	two := turn(main)
	side := append(slices.Clone(main[:2]), user("summarize the conversation"))
	turn(side)
	turn(side)
	main = append(main, assistant(two.text), user("and on"))
	turn(main)
	reads := modelReads(t, model, "SIDE")
	if len(reads) != 5 {
		t.Fatalf("%d requests", len(reads))
	}
	mainOne, mainTwo, sideOne, sideAgain, mainThree := reads[0], reads[1], reads[2], reads[3], reads[4]
	if !goesOn(mainTwo, mainThree, len(mainTwo.messages)) {
		t.Fatalf("the main run was disturbed:\n%q\n%q", mainTwo.messages, mainThree.messages)
	}
	if !goesOn(mainOne, sideOne, len(mainOne.messages)) || !slices.Equal(sideOne.messages, sideAgain.messages) {
		t.Fatalf("the side request read otherwise:\n%q\n%q\n%q", mainOne.messages, sideOne.messages, sideAgain.messages)
	}
}

// A conversation is its caller's and session's alone: another session's,
// of the same name, has a run, a folder and a session of its own, and
// never reaches the first's.
func TestRealEngineKeepsCallersApart(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	keys := map[string]bool{}
	turn := func(by app.BridgeCaller, items []*apppb.BridgeItem) {
		req := &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items}
		keys[runKey(by, req)] = true
		serveAs(t, a, by, req)
	}
	turn(callerA, []*apppb.BridgeItem{user("APART private message")})
	other := app.BridgeCaller{Node: "node-b", Session: callerA.Session}
	for _, by := range []app.BridgeCaller{callerB, other} {
		turn(by, []*apppb.BridgeItem{user("APART first of another")})
	}
	turn(callerA, []*apppb.BridgeItem{user("APART private message"), assistant("ok"), user("APART second of a")})
	if len(keys) != 3 {
		t.Fatal("callers share a key")
	}
	root, err := filepath.EvalSymlinks(a.Engine)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	for key := range keys {
		if a.engineFolders[projectFolder(filepath.Join(root, "work", key))] != 1 {
			t.Error("caller missing its own working folder")
		}
	}
	folders := len(a.engineFolders)
	a.mu.Unlock()
	if folders != 3 {
		t.Fatalf("%d folders for three callers", folders)
	}
	reads := modelReads(t, model, "APART")
	first, last := reads[0], reads[len(reads)-1]
	if !goesOn(first, last, len(first.messages)) || strings.Contains(strings.Join(last.messages, ""), "another") {
		t.Fatalf("a caller's conversation reached another's:\n%q\n%q", first.messages, last.messages)
	}
	for _, r := range reads[1:3] {
		text := strings.Join(r.messages, "")
		if strings.Contains(text, "private message") || strings.Contains(text, a.Engine) {
			t.Fatal("another caller saw the first message or a private folder")
		}
	}
}

// A long final answer after thinking, streamed slowly, reaches the caller
// whole, stop and all, as one going on to a tool call does, with nothing
// after its stop.
func TestRealEngineSendsALongAnswerWhole(t *testing.T) {
	long := strings.Repeat("synthetic words of a long answer. ", 500)
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		blocks := []fakemodel.Block{fakemodel.Thinking(""), fakemodel.Text(long)}
		if strings.Contains(r.LastUserText(), "use the tool") {
			blocks = append(blocks, fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"}))
		}
		return fakemodel.AnthropicReply{Blocks: blocks, Pieces: 200, Pace: 50 * time.Millisecond}
	})
	a := newRealEngine(t, model.URL())
	ask := func(items []*apppb.BridgeItem) answer {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var got answer
		err := a.Serve(ctx, callerA, nil, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items, Tools: echoTool},
			func(e *apppb.BridgeEvent) error {
				if got.stop != 0 {
					t.Errorf("%v after the stop", e)
				}
				switch k := e.GetKind().(type) {
				case *apppb.BridgeEvent_Text:
					got.text += k.Text
				case *apppb.BridgeEvent_Call:
					got.calls = append(got.calls, k.Call)
				case *apppb.BridgeEvent_Stop:
					got.stop = k.Stop.GetReason()
				case *apppb.BridgeEvent_Error:
					t.Errorf("failed: %v", k.Error)
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	items := []*apppb.BridgeItem{user("please use the tool")}
	first := ask(items)
	if first.text != long || len(first.calls) != 1 || first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		t.Fatalf("tool answer: %d of %d bytes, %d calls, stop %v", len(first.text), len(long), len(first.calls), first.stop)
	}
	items = append(items, assistant(first.text), call(first.calls[0]), result(first.calls[0].GetId(), "echoed"))
	second := ask(items)
	if second.text != long || second.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END {
		t.Fatalf("final answer: %d of %d bytes, stop %v", len(second.text), len(long), second.stop)
	}
}

// Include both the default and redirected config. WalkDir skips live
// project links: their private targets are checked after release.
func scanShared(t *testing.T, home, config, engine string) {
	t.Helper()
	for root := range map[string]bool{filepath.Join(home, ".claude.json"): true, filepath.Join(home, ".claude"): true, config: true, config + ".json": true} {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !e.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if bytes.Contains(b, []byte("BRIDGE_")) {
				t.Errorf("conversation marker in %s", filepath.Base(path))
			}
			if bytes.Contains(b, []byte(engine)) || bytes.Contains(b, []byte("lastSessionId")) {
				t.Logf("path or session metadata in %s", filepath.Base(path))
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
}
