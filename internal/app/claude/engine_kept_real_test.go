//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestRealEngineKeptPrefix(t *testing.T) {
	for _, mode := range []string{"restart", "session_end", "eviction"} {
		t.Run(mode, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			caller := callerA
			caller.Session = "kept-test-session"
			turn := &apppb.BridgeTurn{Conversation: "kept", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_PREFIX " + strings.Repeat("synthetic content. ", 1000))}}
			turn.Items = append(turn.Items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}}})
			nativeServe(t, a, caller, turn)
			turn.Items = append(turn.Items, assistant("ok"), user("second"))
			nativeServe(t, a, caller, turn)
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
				assertNoNativeFiles(t, a)
				a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
				t.Cleanup(a.Close)
				setNativeAccount(a, "synthetic@example.invalid")
			case "session_end":
				if err := a.Release(context.Background(), caller.Session, true); err != nil {
					t.Fatal(err)
				}
			case "eviction":
				a.bridgeRuns().Max = 1
				serveAs(t, a, caller, &apppb.BridgeTurn{Conversation: "other", Model: "claude-fake", Items: []*apppb.BridgeItem{user("other")}})
			}
			turn.Items = append(turn.Items, assistant("ok"), user("third"))
			nativeServe(t, a, caller, turn)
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

func TestRealEngineKeptLengthExportsPersistedPrefix(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("partial")}, StopReason: "max_tokens"}
	})
	a := nativeRealEngine(t, model.URL())
	turn := &apppb.BridgeTurn{Conversation: "length", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_LENGTH")}}
	got := nativeServe(t, a, callerA, turn)
	if !strings.Contains(got.text, "partial") || got.err == nil {
		t.Fatalf("length-limited answer: %+v", got)
	}
	if got.native == nil {
		t.Fatal("length-limited answer lost its persisted prefix")
	}
	a.Close()
	assertNoNativeFiles(t, a)
}

func TestRealEngineKeptPendingHybrid(t *testing.T) {
	for _, mode := range []string{"live_reference", "restart_pending", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				if len(r.ToolResults()) == 0 && !strings.Contains(r.LastUserText(), goOn) {
					return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("calling"), fakemodel.ToolUse("toolu_kept", "echo", map[string]any{"say": "hi"})}}
				}
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			caller := callerA
			caller.Session = "kept-test-session"
			turn := &apppb.BridgeTurn{Conversation: "pending", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("KEPT_PENDING use the tool")}}
			got := nativeServe(t, a, caller, turn)
			if got.native == nil || len(got.calls) != 1 {
				t.Fatalf("pending answer: %+v", got)
			}
			pending := got.native
			var binding nativeBinding
			if err := json.Unmarshal(pending.Binding, &binding); err != nil {
				t.Fatal(err)
			}
			turn.Items = append(turn.Items, assistant(got.text), call(got.calls[0]), result(got.calls[0].Id, "result"))
			if mode == "live_reference" {
				if got := nativeServe(t, a, caller, turn); got.text != "ok" {
					t.Fatalf("live answer: %+v", got)
				}
			}
			live := modelReads(t, model, "KEPT_PENDING")
			a.Close()
			assertNoNativeFiles(t, a)
			if mode != "live_reference" && len(model.Requests()) != 1 {
				t.Fatal("closing parked tools made an unrequested model call")
			}
			a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
			t.Cleanup(a.Close)
			setNativeAccount(a, "synthetic@example.invalid")
			turn.Native = pending
			if mode == "ambiguous" {
				turn.Items[1] = assistant("edited assistant")
			}
			if got := nativeServe(t, a, caller, turn); got.text != "ok" {
				t.Fatalf("hybrid answer: %+v", got)
			}
			if mode == "ambiguous" {
				if a.kept[binding.ID] != nil {
					t.Fatal("ambiguous history resumed the native session")
				}
			} else {
				if a.kept[binding.ID] == nil {
					t.Fatal("pending session was reconstructed")
				}
				reads := modelReads(t, model, "KEPT_PENDING")
				if mode == "live_reference" {
					if len(reads) != 3 {
						t.Fatalf("requests: %d", len(reads))
					}
					assertCachedPrefix(t, live[1], reads[2], len(live[1].messages)-1)
				} else {
					if len(reads) != 2 {
						t.Fatalf("requests: %d", len(reads))
					}
					assertCachedPrefix(t, live[0], reads[1], len(live[0].messages))
					blocks, _ := json.Marshal([]any{saidText{Type: "text", Text: "calling"}, toolUse{Type: "tool_use", ID: "toolu_kept", Name: "echo", Input: json.RawMessage(`{"say":"hi"}`)}})
					if reads[1].messages[len(live[0].messages)] != "assistant "+readContent(blocks) {
						t.Fatal("native assistant tool_use prefix changed")
					}
				}
			}
			a.Close()
			assertNoNativeFiles(t, a)
		})
	}
}

func TestRealEngineKeptFork(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	caller := callerA
	caller.Session = "kept-test-session"
	turn := &apppb.BridgeTurn{Conversation: "fork", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_FORK original")}}
	nativeServe(t, a, caller, turn)
	turn.Items = append(turn.Items, assistant("ok"), user("second"))
	nativeServe(t, a, caller, turn)
	live := modelReads(t, model, "KEPT_FORK")
	var original string
	for id := range a.kept {
		original = id
	}
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	setNativeAccount(a, "synthetic@example.invalid")
	originalBlob := turn.Native
	turn.Items = append(turn.Items, assistant("ok"), user("fork continuation"))
	turn.Items[0] = user("KEPT_FORK edited")
	nativeServe(t, a, caller, turn)
	if len(a.kept) != 1 || a.kept[original] != nil {
		t.Fatal("fork resumed the original native session")
	}
	turn.Native = originalBlob
	turn.Items[0] = user("KEPT_FORK original")
	turn.Items[len(turn.Items)-1] = user("third")
	nativeServe(t, a, caller, turn)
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
	a := nativeRealEngine(t, model.URL())
	caller := callerA
	caller.Session = "kept-test-session"
	turn := &apppb.BridgeTurn{Conversation: "cancel", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("KEPT_CANCEL first")}}
	nativeServe(t, a, caller, turn)
	turn.Items = append(turn.Items, assistant("ok"), user("cancel input"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var interrupted *apppb.BridgeNative
	data := append([]byte(nil), turn.Native.Data...)
	go func() {
		done <- a.Serve(ctx, caller, nil, turn, func(e *apppb.BridgeEvent) error {
			if d := e.GetNative(); d != nil {
				if d.Offset == 0 {
					data = nil
				}
				if d.Offset != uint64(len(data)) {
					return fmt.Errorf("native offset")
				}
				data = append(data, d.Data...)
				if len(d.Mac) != 0 {
					interrupted = &apppb.BridgeNative{Data: append([]byte(nil), data...), Binding: d.Binding, Mac: d.Mac}
				}
			}
			return nil
		})
	}()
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
	if got := nativeServe(t, a, caller, turn); got.text != "ok" {
		t.Fatalf("recovered answer: %+v", got)
	}
	requests := model.Requests()
	if strings.Contains(string(requests[len(requests)-1].Body), "cancel input") {
		t.Fatal("cancelled input leaked into reconstructed history")
	}

	if interrupted == nil {
		t.Fatal("interrupted run lost its persisted prefix")
	}
	if err := a.Release(context.Background(), caller.Session, true); err != nil {
		t.Fatal(err)
	}
	turn.Native = interrupted
	turn.Items[len(turn.Items)-1] = user("cancel input")
	turn.Items = append(turn.Items, assistant("stopped"), user("continue after interruption"))
	if got := nativeServe(t, a, caller, turn); got.text != "ok" {
		t.Fatalf("hybrid interrupted answer: %+v", got)
	}
	var binding nativeBinding
	if err := json.Unmarshal(interrupted.Binding, &binding); err != nil {
		t.Fatal(err)
	}
	if a.kept[binding.ID] == nil {
		t.Fatal("interrupted run was reconstructed")
	}
}

func setNativeAccount(a *Agent, email string) {
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic", Email: email}}
}
func nativeRealEngine(t *testing.T, url string) *Agent {
	a := newRealEngine(t, url)
	setNativeAccount(a, "synthetic@example.invalid")
	return a
}
func nativeServe(t *testing.T, a *Agent, caller app.BridgeCaller, turn *apppb.BridgeTurn) answer {
	got := serveAs(t, a, caller, turn)
	if got.native != nil {
		turn.Native = got.native
	}
	return got
}

func assertNoNativeFiles(t *testing.T, a *Agent) {
	t.Helper()
	err := filepath.WalkDir(a.Engine, func(path string, e fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Type().IsRegular() && e.Name() != "native.key" {
			t.Errorf("engine retained a run file: %s", filepath.Base(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRealNativeSwitchTargets(t *testing.T) {
	for _, atB := range []bool{false, true} {
		t.Run(fmt.Sprint("turns-at-B=", atB), func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			caller := callerA
			caller.Session = "native-switch-session"
			turn := &apppb.BridgeTurn{Conversation: "switch", Model: "claude-fake", System: "BRIDGE_SYSTEM", Items: []*apppb.BridgeItem{user("NATIVE_SWITCH first")}}
			nativeServe(t, a, caller, turn)
			blobA := turn.Native
			if blobA == nil {
				t.Fatal("no caller checkpoint")
			}
			var bound nativeBinding
			if err := json.Unmarshal(blobA.Binding, &bound); err != nil {
				t.Fatal(err)
			}
			live := modelReads(t, model, "NATIVE_SWITCH")[0]
			a.Close()
			assertNoNativeFiles(t, a)
			b := &Agent{Command: a.Command, Projects: a.Projects, Engine: filepath.Join(filepath.Dir(a.Engine), "engine-B")}
			setNativeAccount(b, "synthetic@example.invalid")
			t.Cleanup(b.Close)
			if atB {
				turn.Items = append(turn.Items, assistant("ok"), user("at B"))
				nativeServe(t, b, caller, turn)
				if b.kept[bound.ID] != nil {
					t.Fatal("B accepted A's native session")
				}
			}
			b.Close()
			assertNoNativeFiles(t, b)
			a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
			setNativeAccount(a, "synthetic@example.invalid")
			t.Cleanup(a.Close)
			turn.Native = blobA
			turn.Items = append(turn.Items, assistant("ok"), user("back at A"))
			if got := nativeServe(t, a, caller, turn); got.text != "ok" {
				t.Fatalf("answer: %+v", got)
			}
			resumed := a.kept[bound.ID] != nil
			if resumed == atB {
				t.Fatalf("resumed=%v with turns-at-B=%v", resumed, atB)
			}
			if !atB {
				reads := modelReads(t, model, "NATIVE_SWITCH")
				assertCachedPrefix(t, live, reads[len(reads)-1], len(live.messages))
			}
		})
	}
}
