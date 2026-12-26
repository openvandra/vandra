package claude

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestSessionContextWindows(t *testing.T) {
	for _, tc := range []struct {
		model               string
		provider, cli, want int64
	}{
		{"opus", 0, 0, 0},
		{"opus[1m]", 0, 0, 1_000_000},
		{"sonnet", 0, 0, 0},
		{"haiku", 0, 0, 0},
		{"fable", 0, 0, 0},
		{"claude-fable-5-2", 0, 0, 1_000_000},
		{"claude-haiku-5-5", 0, 0, 1_000_000},
		{"claude-sonnet-5-5", 0, 0, 1_000_000},
		{"claude-sonnet-4-5-20250929", 0, 0, 200_000},
		{"claude-opus-5-5", 0, 0, 1_000_000},
		{"deepseek-flash", 0, 0, 1_048_576},
		{"deepseek-v4-flash", 0, 0, 1_048_576},
		{"unknown", 0, 0, 0},
		{"unknown[1m]", 0, 0, 0},
		{"opus[1m]", 0, 128_000, 128_000},
		{"opus", 64_000, 128_000, 64_000},
		{"unknown", 32_000, 0, 32_000},
	} {
		t.Run(tc.model, func(t *testing.T) {
			a := new(Agent)
			p := &app.Provider{ID: "p", ContextWindow: tc.provider}
			var f frame
			if err := json.Unmarshal([]byte(`{"type":"result","subtype":"success","modelUsage":{"main":{"contextWindow":`+strconv.FormatInt(tc.cli, 10)+`},"background":{"contextWindow":42}}}`), &f); err != nil {
				t.Fatal(err)
			}
			frames := make(chan frame, 2)
			frames <- frame{Type: "assistant", UUID: "message", Message: json.RawMessage(`{"id":"reply","model":"main"}`)}
			frames <- f
			turn := newTurn(t.Context(), new(process), &recorder{h: new(harness)}, "", "")
			if err := a.follow(turn, app.SessionRef{ID: sid, Provider: p, Model: tc.model}, frames); err != nil {
				t.Fatal(err)
			}
			got, err := a.ContextWindows(t.Context(), []*apppb.PluginContextWindow{{SessionId: sid, Provider: p.ID, ProviderWindow: p.ContextWindow, Model: tc.model}})
			if err != nil || len(got) != 1 || got[0] != tc.want {
				t.Fatalf("windows %v, %v; want %d", got, err, tc.want)
			}
			env, err := providerEnv(nil, p)
			if err != nil {
				t.Fatal(err)
			}
			if tc.provider == 0 && len(env) != 0 || tc.provider > 0 && !slices.Contains(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW="+strconv.FormatInt(got[0], 10)) {
				t.Fatalf("compaction environment %v", env)
			}
		})
	}
}

func TestWindowFromResolvedModel(t *testing.T) {
	a := new(Agent)
	entries := []*apppb.PluginContextWindow{
		{Model: "opus[1m]", ReportedModel: "claude-opus-4-5-20251101", CatalogWindow: 200_000},
		{Model: "opus", ReportedModel: "claude-opus-5-5", CatalogWindow: 1_000_000},
		{Model: "opus", ReportedWindow: 128_000, CatalogWindow: 1_000_000},
	}
	got, err := a.ContextWindows(t.Context(), entries)
	if err != nil || !slices.Equal(got, []int64{1_000_000, 1_000_000, 128_000}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}

func TestEngineLearnsTheAnsweringModelsWindow(t *testing.T) {
	const several = `{"claude-opus-5-5":{"contextWindow":1000000},"claude-haiku-4-5":{"contextWindow":200000}}`
	for _, tc := range []struct {
		model, usage string
		want         int64
	}{
		{"claude-opus-5-5", several, 1_000_000},
		{"opus", several, 1_000_000},
		{"opus[1m]", several, 1_000_000},
		{"claude-opus-5-5[1m]", several, 1_000_000},
		{"opus", `{"claude-opus-5-5[1m]":{"contextWindow":1000000},"other":{"contextWindow":42}}`, 1_000_000},
		{"fable", `{"claude-fable-5-2":{"contextWindow":1000000}}`, 1_000_000},
		{"claude-opus-5-5", `{"claude-opus-5-5[1m]":{"contextWindow":1000000},"other":{"contextWindow":42}}`, 1_000_000},
		{"", `{"claude-haiku-4-5":{"contextWindow":200000}}`, 0},
		{"claude-opus-5-5", `{"claude-haiku-4-5":{"contextWindow":200000}}`, 0},
		{"claude-opus-5-5", `{"claude-opus-4-5":{"contextWindow":200000}}`, 0},
		{"sonnet", several, 0},
	} {
		t.Run(tc.model, func(t *testing.T) {
			p := &process{init: json.RawMessage(`{"models":[{"value":"opus","resolvedModel":"claude-opus-5-5"}]}`)}
			r := &run{p: p, windows: new(bridgeconv.Windows), model: "picked"}
			a := answering{r: r, model: tc.model}
			var f frame
			if err := json.Unmarshal([]byte(`{"type":"result","modelUsage":`+tc.usage+`}`), &f); err != nil {
				t.Fatal(err)
			}
			a.learn(f)
			if got := r.windows.Of(r.model); got != tc.want {
				t.Fatalf("window %d, want %d", got, tc.want)
			}
		})
	}
}

func TestBridgeLearnsOnlyFromCompletedAnswers(t *testing.T) {
	const end = apppb.BridgeStopReason_BRIDGE_STOP_REASON_END
	for _, tc := range []struct {
		name, model string
		ended       apppb.BridgeStopReason
		failed      bool
		want        int64
	}{
		{"completed", "claude-haiku-4-5", end, false, 200_000},
		{"failed", "claude-haiku-4-5", end, true, 0},
		{"missing stop", "claude-haiku-4-5", 0, false, 0},
		{"missing model", "", end, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f frame
			if err := json.Unmarshal([]byte(`{"type":"result","modelUsage":{"claude-haiku-4-5":{"contextWindow":200000}}}`), &f); err != nil {
				t.Fatal(err)
			}
			f.IsError = tc.failed
			r := &run{windows: new(bridgeconv.Windows), model: "picked"}
			a := answering{r: r, model: tc.model, ended: tc.ended, send: func(*apppb.BridgeEvent) error { return nil }}
			if _, err := a.frame(f); err != nil {
				t.Fatal(err)
			}
			if got := r.windows.Of(r.model); got != tc.want {
				t.Fatalf("window %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDefaultSessionsKeepTheirWindowsAndProcesses(t *testing.T) {
	h := newHarness(t)
	const other = "sessionbbbbbbbbbbbbbbbbbba"
	for range 2 {
		for _, tc := range []struct{ id, prompt string }{{sid, "window-small"}, {other, "window-large"}} {
			h.ref.ID = tc.id
			if _, err := h.turn(ctx(t), tc.prompt); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := h.agent.ContextWindows(t.Context(), []*apppb.PluginContextWindow{
		{SessionId: sid}, {SessionId: other}, {SessionId: sid, Provider: "changed"}, {SessionId: other, Model: "different"},
	})
	if err != nil || !slices.Equal(got, []int64{128_000, 1_000_000, 0, 0}) {
		t.Fatalf("windows %v, %v", got, err)
	}
	if log := h.logLines(); len(log) != 2 {
		t.Fatalf("expected one launch per session, got %q", log)
	}
}

func TestNewSessionsCanStillReportWindowsWhenTheCacheFills(t *testing.T) {
	a := new(Agent)
	var f frame
	if err := json.Unmarshal([]byte(`{"modelUsage":{"main":{"contextWindow":65536}}}`), &f); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= maxSessionWindows; i++ {
		a.learnWindow(app.SessionRef{ID: strconv.Itoa(i)}, &turn{model: "main"}, f)
	}
	got, err := a.ContextWindows(t.Context(), []*apppb.PluginContextWindow{{SessionId: "0"}, {SessionId: strconv.Itoa(maxSessionWindows)}})
	if err != nil || !slices.Equal(got, []int64{0, 65536}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}

func TestBackgroundResultsDoNotSetTheSessionWindow(t *testing.T) {
	a := new(Agent)
	tr := newTurn(t.Context(), new(process), &recorder{h: new(harness)}, "", "")
	tr.owed = 1
	frames := make(chan frame, 4)
	frames <- frame{Type: "assistant", UUID: "first", Message: json.RawMessage(`{"id":"first","model":"background"}`)}
	var background frame
	if err := json.Unmarshal([]byte(`{"type":"result","subtype":"success","modelUsage":{"background":{"contextWindow":123}}}`), &background); err != nil {
		t.Fatal(err)
	}
	frames <- background
	frames <- frame{Type: "assistant", UUID: "second", Message: json.RawMessage(`{"id":"second","model":"main"}`)}
	frames <- frame{Type: "result", Subtype: "success"}
	if err := a.follow(tr, app.SessionRef{ID: sid}, frames); err != nil {
		t.Fatal(err)
	}
	if n := a.contextWindow(&apppb.PluginContextWindow{SessionId: sid}); n != 0 {
		t.Fatalf("learned background window %d", n)
	}
}
