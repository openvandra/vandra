//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	osuser "os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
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
	got := serve(t, a, turn)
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
	if _, err := os.Stat(a.Engine); !os.IsNotExist(err) {
		t.Fatalf("engine retained: %v", err)
	}
	folders, err := os.ReadDir(a.Projects)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(config, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte("BRIDGE_")) {
			t.Errorf("conversation retained in %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(folders) != 0 {
		t.Fatalf("engine projects retained: %v", folders)
	}
}

// realEnv has a real Claude Code, run by a test, use home and config only,
// and a fake model at url with a synthetic key: never an account.
func realEnv(t *testing.T, home, config, url string) {
	for key, value := range map[string]string{
		"HOME": home, "CLAUDE_CONFIG_DIR": config,
		"ANTHROPIC_API_KEY": "synthetic-key", "ANTHROPIC_BASE_URL": url,
		"ANTHROPIC_MODEL": "claude-fake", "ANTHROPIC_SMALL_FAST_MODEL": "claude-fake",
		"DISABLE_AUTOUPDATER": "1", "DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1",
	} {
		t.Setenv(key, value)
	}
}

// What a real Claude Code sends its model goes on from what it sent
// before, its system, tools and parameters the same, across tool calls,
// across its run ending between turns, to make room, across the engine
// ending altogether, as an Exit restarting does, and across the caller
// going to another engine on another machine and back: each goes on from
// the record the caller keeps, which names nothing of either machine.
func TestRealEngineResumesWithWhatTheModelRead(t *testing.T) {
	realHome, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	me, _ := osuser.Current()
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) != 0 {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("synthetic thought"), fakemodel.Text("got it")}}
		}
		if strings.Contains(r.LastUserText(), "use the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("calling"), fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	// Each engine its own machine: its own home, Claude Code configuration
	// and engine folder.
	type machine struct {
		agent        *Agent
		home, config string
	}
	newMachine := func() *machine {
		home := t.TempDir()
		config := filepath.Join(home, ".claude")
		m := &machine{&Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}, home, config}
		t.Cleanup(func() { m.agent.Close() })
		return m
	}
	a, b := newMachine(), newMachine()
	k := newKeeper(t)
	turn := func(m *machine, items []*apppb.BridgeItem) answer {
		realEnv(t, m.home, m.config, model.URL())
		return serveAs(t, m.agent, k.caller(callerA), &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items, Tools: echoTool})
	}
	pixel := &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}
	items := []*apppb.BridgeItem{user("look"), {Kind: &apppb.BridgeItem_Image{Image: pixel}}, user("please use the tool")}
	first := turn(a, items)
	if len(first.calls) != 1 {
		t.Fatalf("first answer %+v", first)
	}
	c := first.calls[0]
	items = append(items, assistant(first.text), call(c), &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{
		CallId: c.GetId(), Text: "echoed", Images: []*apppb.BridgeImage{pixel},
	}}})
	second := turn(a, items)
	// Another conversation, with one run at a time, ends this one's.
	a.agent.bridgeRuns().Max = 1
	serve(t, a.agent, &apppb.BridgeTurn{Conversation: "other", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("another")}})
	items = append(items, assistant(second.text), user("and now"))
	third := turn(a, items)
	a.agent.closeAllRuns()
	a.agent = &Agent{Command: "claude", Projects: a.agent.Projects, Engine: a.agent.Engine}
	items = append(items, assistant(third.text), user("and then"))
	fourth := turn(a, items)
	items = append(items, assistant(fourth.text), user("and elsewhere"))
	fifth := turn(b, items)
	items = append(items, assistant(fifth.text), user("and back"))
	turn(a, items)

	kept := 0
	if err := filepath.WalkDir(k.store.Root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || filepath.Ext(path) != ".data" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		kept++
		// The test's own temporary folders, the engines' among them, not
		// the system's: the neutral folder lies there on Linux.
		for _, name := range []string{realHome, a.home, b.home, a.agent.Engine, b.agent.Engine, filepath.Dir(a.home), host, "/" + me.Username + "/"} {
			if name != "" && bytes.Contains(data, []byte(name)) {
				t.Errorf("the record kept names %q of an engine's machine", name)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Fatalf("%d records kept", kept)
	}

	type read struct {
		System, Tools, Thinking json.RawMessage
		Model                   string
		Messages                []struct {
			Role    string
			Content json.RawMessage
		}
	}
	var prev []string
	var prevRead read
	var requests []fakemodel.AnthropicRequest
	for _, req := range model.Requests() {
		if bytes.Contains(req.Body, []byte("please use the tool")) {
			requests = append(requests, req)
		}
	}
	if len(requests) != 6 {
		t.Fatalf("%d model requests", len(requests))
	}
	for i, req := range requests {
		var r read
		if err := json.Unmarshal(req.Body, &r); err != nil {
			t.Fatal(err)
		}
		var msgs []string
		for _, m := range r.Messages {
			msgs = append(msgs, m.Role+" "+readContent(m.Content))
		}
		if i > 0 && (len(msgs) <= len(prev) || !slices.Equal(msgs[:len(prev)], prev) ||
			!bytes.Equal(r.System, prevRead.System) || !bytes.Equal(r.Tools, prevRead.Tools) ||
			!bytes.Equal(r.Thinking, prevRead.Thinking) || r.Model != prevRead.Model) {
			t.Fatalf("request %d does not go on from the one before:\n%q\n%q", i, prev, msgs)
		}
		prev, prevRead = msgs, r
	}
}

// readContent is content as the model reads it: a string is one text
// block, and where Claude Code marks the cache is not what is read.
func readContent(raw json.RawMessage) string {
	var blocks []map[string]any
	if json.Unmarshal(raw, &blocks) != nil {
		var text string
		_ = json.Unmarshal(raw, &text)
		blocks = []map[string]any{{"type": "text", "text": text}}
	}
	for _, b := range blocks {
		delete(b, "cache_control")
	}
	out, _ := json.Marshal(blocks)
	return string(out)
}

// syntheticPNG is a one-pixel image.
var syntheticPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

// A conversation seeded from its caller's own Claude Code record goes on,
// after its run ends, on another engine from the record the caller keeps,
// its model reading what it read before.
func TestRealEngineResumesASeededConversationElsewhere(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	const seedSession = "0f8fad5b-d9cb-469f-a165-70867728950e"
	head := `"isSidechain":false,"userType":"external","entrypoint":"cli","cwd":"/home/someone/project","sessionId":"` + seedSession + `","version":"2.1.327","gitBranch":"main","timestamp":"2026-01-01T00:00:00Z"`
	seed := `{"parentUuid":null,` + head + `,"type":"user","uuid":"a0000000-0000-4000-8000-000000000001","promptId":"p","permissionMode":"default","message":{"role":"user","content":"SEED_QUESTION"}}` + "\n" +
		`{"parentUuid":"a0000000-0000-4000-8000-000000000001",` + head + `,"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000002","message":{"id":"msg_seed","type":"message","role":"assistant","model":"claude-fake","content":[{"type":"text","text":"SEED_ANSWER"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":2}}}` + "\n"
	k := newKeeper(t)
	caller := k.caller(callerA)
	caller.Seed = func(context.Context) (*apppb.BridgeSeed, error) {
		return &apppb.BridgeSeed{Agent: "claude", Record: []byte(seed), Whole: true}, nil
	}
	type machine struct {
		agent        *Agent
		home, config string
	}
	newMachine := func() *machine {
		home := t.TempDir()
		config := filepath.Join(home, ".claude")
		m := &machine{&Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}, home, config}
		t.Cleanup(func() { m.agent.Close() })
		return m
	}
	a, b := newMachine(), newMachine()
	turn := func(m *machine, items []*apppb.BridgeItem) answer {
		realEnv(t, m.home, m.config, model.URL())
		return serveAs(t, m.agent, caller, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items})
	}
	items := []*apppb.BridgeItem{user("SEED_QUESTION"), assistant("SEED_ANSWER"), user("and now")}
	first := turn(a, items)
	a.agent.closeAllRuns()
	items = append(items, assistant(first.text), user("and elsewhere"))
	turn(b, items)

	var reads [][]string
	for _, req := range model.Requests() {
		if !bytes.Contains(req.Body, []byte("SEED_QUESTION")) {
			continue
		}
		var r struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.Unmarshal(req.Body, &r); err != nil {
			t.Fatal(err)
		}
		var msgs []string
		for _, m := range r.Messages {
			msgs = append(msgs, m.Role+" "+readContent(m.Content))
		}
		reads = append(reads, msgs)
	}
	if len(reads) != 2 || bytes.Contains([]byte(reads[0][0]), []byte("conversation_so_far")) {
		t.Fatalf("model requests: %q", reads)
	}
	if len(reads[1]) <= len(reads[0]) || !slices.Equal(reads[1][:len(reads[0])], reads[0]) {
		t.Fatalf("the seeded conversation did not go on from its record:\n%q\n%q", reads[0], reads[1])
	}
}

// A long final answer after thinking, streamed slowly, reaches the caller
// whole, stop and all, before its record is kept, as one going on to a
// tool call reaches it whole: the record is kept here only once the
// caller has the stop, as over a link too slow to keep it sooner.
func TestRealEngineSendsALongAnswerWholeBeforeItsRecord(t *testing.T) {
	long := strings.Repeat("synthetic words of a long answer. ", 500)
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		blocks := []fakemodel.Block{fakemodel.Thinking(""), fakemodel.Text(long)}
		if strings.Contains(r.LastUserText(), "use the tool") {
			blocks = append(blocks, fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"}))
		}
		return fakemodel.AnthropicReply{Blocks: blocks, Pieces: 200, Pace: 50 * time.Millisecond}
	})
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	realEnv(t, home, config, model.URL())
	a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}
	t.Cleanup(a.Close)
	k := newKeeper(t)
	ask := func(items []*apppb.BridgeItem) answer {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var got answer
		caller := k.caller(callerA)
		stopped := make(chan struct{})
		caller.Records = gatedRecords{caller.Records, stopped}
		err := a.Serve(ctx, caller, nil, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: items, Tools: echoTool},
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
					close(stopped)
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
	heads, err := k.caller(callerA).Records.Recall(context.Background(), &apppb.BridgeRecall{})
	if err != nil || len(heads.GetRecords()) != 1 {
		t.Fatalf("records kept: %v, %v", heads, err)
	}
}
