//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestRealEngineKeptPrefix(t *testing.T) {
	for _, mode := range []string{"restart", "session_end", "eviction"} {
		t.Run(mode, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
			})
			a := newRealEngine(t, model.URL())
			caller := callerA
			caller.Session = "kept-test-session"
			caller.KeepTranscripts = true
			turn := &apppb.BridgeTurn{Conversation: "kept", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_PREFIX " + strings.Repeat("synthetic content. ", 1000))}}
			turn.Items = append(turn.Items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}}})
			serveAs(t, a, caller, turn)
			turn.Items = append(turn.Items, assistant("ok"), user("second"))
			serveAs(t, a, caller, turn)
			live := modelReads(t, model, "KEPT_PREFIX")
			var original string
			for id := range a.kept {
				original = id
			}
			if original == "" {
				t.Fatal("native checkpoint not kept")
			}
			if _, err := os.Stat(filepath.Join(a.keptStore().dir(original), "project", original+".jsonl")); err != nil {
				t.Fatalf("native transcript outside engine: %v", err)
			}
			if history, err := a.History(context.Background(), 10); err != nil || len(history) != 0 {
				t.Fatalf("engine leaked into local history: %v %v", history, err)
			}
			if err := filepath.WalkDir(filepath.Dir(a.Projects), func(path string, e fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if e.Type().IsRegular() {
					b, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					if bytes.Contains(b, []byte("KEPT_PREFIX")) {
						t.Error("native conversation escaped engine storage")
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "restart":
				a.Close()
				a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
				t.Cleanup(a.Close)
			case "session_end":
				if err := a.Release(context.Background(), caller.Session, true); err != nil {
					t.Fatal(err)
				}
			case "eviction":
				a.bridgeRuns().Max = 1
				serveAs(t, a, caller, &apppb.BridgeTurn{Conversation: "other", Model: "claude-fake", Items: []*apppb.BridgeItem{user("other")}})
			}
			turn.Items = append(turn.Items, assistant("ok"), user("third"))
			serveAs(t, a, caller, turn)
			if k := a.kept[original]; k == nil || !k.active {
				t.Fatal("native session was reconstructed instead of resumed")
			}
			entries, err := os.ReadDir(a.Projects)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Type()&os.ModeSymlink == 0 {
					t.Fatal("engine native transcript stored in local project history")
				}
			}
			reads := modelReads(t, model, "KEPT_PREFIX")
			if len(reads) != 3 {
				t.Fatalf("requests: %d", len(reads))
			}
			assertCachedPrefix(t, live[1], reads[2], len(live[1].messages))
		})
	}
}

func TestRealEngineKeptPendingReconstructs(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) == 0 && !strings.Contains(r.LastUserText(), goOn) {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("toolu_kept", "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	caller := callerA
	caller.Session = "kept-test-session"
	caller.KeepTranscripts = true
	turn := &apppb.BridgeTurn{Conversation: "pending", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("KEPT_PENDING use the tool")}}
	got := serveAs(t, a, caller, turn)
	if len(got.calls) != 1 {
		t.Fatalf("calls: %v", got.calls)
	}
	if err := a.Release(context.Background(), caller.Session, false); err != nil {
		t.Fatal(err)
	}
	if len(a.kept) != 0 {
		t.Fatal("pending native checkpoint retained")
	}
	if len(model.Requests()) != 1 {
		t.Fatal("closing parked tools made an unrequested model call")
	}
	turn.Items = append(turn.Items, call(got.calls[0]), result(got.calls[0].Id, "result"))
	got = serveAs(t, a, caller, turn)
	if got.text != "ok" {
		t.Fatalf("answer: %+v", got)
	}
}

func TestRealEngineKeptFork(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	caller := callerA
	caller.Session = "kept-test-session"
	caller.KeepTranscripts = true
	turn := &apppb.BridgeTurn{Conversation: "fork", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_FORK original")}}
	serveAs(t, a, caller, turn)
	turn.Items = append(turn.Items, assistant("ok"), user("second"))
	serveAs(t, a, caller, turn)
	live := modelReads(t, model, "KEPT_FORK")
	var original string
	for id := range a.kept {
		original = id
	}
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	turn.Items = append(turn.Items, assistant("ok"), user("fork continuation"))
	turn.Items[0] = user("KEPT_FORK edited")
	serveAs(t, a, caller, turn)
	if len(a.kept) != 2 || a.kept[original] == nil || a.kept[original].active {
		t.Fatal("fork resumed the original native session")
	}
	turn.Items[0] = user("KEPT_FORK original")
	turn.Items[len(turn.Items)-1] = user("third")
	serveAs(t, a, caller, turn)
	reads := modelReads(t, model, "KEPT_FORK")
	if len(reads) != 4 {
		t.Fatalf("requests: %d", len(reads))
	}
	assertCachedPrefix(t, live[1], reads[3], len(live[1].messages))
}

func TestRealEngineKeptCancelledAnswer(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if r.LastUserText() == "cancel input" {
			close(started)
			<-release
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	caller := callerA
	caller.Session = "kept-test-session"
	caller.KeepTranscripts = true
	turn := &apppb.BridgeTurn{Conversation: "cancel", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_CANCEL first")}}
	serveAs(t, a, caller, turn)
	turn.Items = append(turn.Items, assistant("ok"), user("cancel input"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, caller, nil, turn, func(*apppb.BridgeEvent) error { return nil }) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("model not called")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			close(release)
			t.Fatalf("cancelled answer: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("cancel did not end the run")
	}
	close(release)
	if len(a.kept) != 0 {
		t.Fatal("interrupted native checkpoint remained resumable")
	}
	turn.Items[len(turn.Items)-1] = user("recovered input")
	if got := serveAs(t, a, caller, turn); got.text != "ok" {
		t.Fatalf("recovered answer: %+v", got)
	}
	requests := model.Requests()
	if strings.Contains(string(requests[len(requests)-1].Body), "cancel input") {
		t.Fatal("cancelled input leaked into reconstructed history")
	}
}
