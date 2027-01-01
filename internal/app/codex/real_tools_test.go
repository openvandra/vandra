//go:build codexreal

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func echoCall(_ context.Context, _ string, args json.RawMessage) (string, error) {
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	return "echo: " + p.Text, nil
}

func modelToolOutput() string {
	asked.Lock()
	defer asked.Unlock()
	return asked.output
}

func TestRealToolCallReachesOutput(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.Tools = echoTools
	r := &recorder{call: echoCall}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "tool"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0].tool != "echo" {
		t.Fatalf("calls %v", r.calls)
	}
	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(r.calls[0].args, &args); err != nil || args.Text != "hi" {
		t.Fatalf("args %s, %v", r.calls[0].args, err)
	}
	if got := modelToolOutput(); got != "echo: hi" {
		t.Fatalf("model got %q", got)
	}
	s.Native = r.bound[0]
	tr := transcript(t, a, s)
	joined := strings.Join(tr, "\n")
	for _, want := range []string{`:mcp__vandra__echo:TOOL_KIND_UNSPECIFIED:echo:{"text":"hi"}`, ":false:echo: hi"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("rollout lacks %q:\n%s", want, joined)
		}
	}
	inRollout := map[string]bool{}
	for _, l := range tr {
		inRollout[l] = true
	}
	last := map[string]string{}
	for _, l := range r.live {
		id, _, _ := strings.Cut(l, "=")
		last[id] = l
	}
	shownCall, shownResult := false, false
	for id, l := range last {
		if !inRollout[l] {
			t.Errorf("live %s not in rollout as %q", id, l)
		}
		shownCall = shownCall || strings.Contains(l, ":mcp__vandra__echo:TOOL_KIND_UNSPECIFIED:")
		shownResult = shownResult || strings.Contains(l, ":false:echo: hi")
	}
	if !shownCall || !shownResult {
		t.Fatalf("live items %v", last)
	}
	t.Logf("rollout:\n%s", joined)
}

func TestRealToolErrorReachesModel(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.Tools = echoTools
	r := &recorder{call: func(context.Context, string, json.RawMessage) (string, error) {
		return "", errors.New("echo unavailable")
	}}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "tool"}, r); err != nil {
		t.Fatal(err)
	}
	if got := modelToolOutput(); !strings.Contains(got, "Error: echo unavailable") {
		t.Fatalf("model got %q", got)
	}
}

func TestRealCancelEndsToolCall(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.Tools = echoTools
	entered, cancelled := make(chan struct{}), make(chan struct{})
	r := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}}
	ctx, cancel := context.WithCancel(realCtx(t))
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- a.Turn(ctx, s, app.Prompt{Text: "tool"}, r) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("call never entered")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("turn: %v", err)
		}
	case <-time.After(interruptGrace):
		t.Fatal("turn exceeded interrupt grace")
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("call context was not cancelled")
	}
	s.Native = r.bound[0]
	t.Logf("rollout:\n%s", strings.Join(transcript(t, a, s), "\n"))
}

func TestRealToolCallCarriesOnAcrossARestart(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.Tools = echoTools
	entered := make(chan struct{})
	first := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
		close(entered)
		<-ctx.Done()
		return "", ctx.Err()
	}}
	ctx, stop := context.WithCancelCause(realCtx(t))
	defer stop(context.Canceled)
	result := make(chan error, 1)
	go func() { result <- a.Turn(ctx, s, app.Prompt{Text: "tool"}, first) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("call never entered")
	}
	stop(app.ErrDetached)
	select {
	case err := <-result:
		if !errors.Is(err, app.ErrDetached) {
			t.Fatalf("turn: %v", err)
		}
	case <-time.After(interruptGrace):
		t.Fatal("turn did not detach")
	}
	a.Close()
	s.Native = first.bound[0]
	r := &recorder{call: echoCall}
	if err := a.Reattach(realCtx(t), s, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0].tool != "echo" {
		t.Fatalf("calls %v", r.calls)
	}
	if got := modelToolOutput(); got != "echo: hi" {
		t.Fatalf("model got %q", got)
	}
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "=agent:Done: tool") {
		t.Fatalf("turn did not finish:\n%s", tr)
	}
}

func TestRealResumeAddsMissingCards(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.Tools = echoTools
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "before"}, r); err != nil {
		t.Fatal(err)
	}
	original := r.bound[0]
	a.Close()
	s.Tools = append(s.Tools, app.Tool{Name: "ui_show"})
	for _, fork := range []bool{false, true} {
		if fork {
			s.Native, s.ForkFrom = "", original
		} else {
			s.Native = original
		}
		out := &recorder{answer: optionAllow}
		if err := a.Turn(realCtx(t), s, app.Prompt{Text: "show-card"}, out); err != nil {
			t.Fatal(err)
		}
		if fork {
			s.Native = out.bound[0]
		}
		for _, items := range [][]string{out.live, transcript(t, a, s)} {
			tr := strings.Join(items, "\n")
			if !strings.Contains(tr, `"surfaceId":"pick"`) || !strings.Contains(tr, `"a2ui":`) {
				t.Fatalf("missing card (fork=%v): %s", fork, tr)
			}
		}
	}
}
