package bridgeconv

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

type diskRun struct {
	Conversation
	path string
}

func (r *diskRun) Conv() *Conversation { return &r.Conversation }
func (*diskRun) Alive() bool           { return true }
func (r *diskRun) Close()              { _ = os.RemoveAll(r.path) }

func TestReleaseWaitsForStartingRunCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runs := &Runs[*diskRun]{Max: 1}
	path := filepath.Join(t.TempDir(), "conversation")
	entered := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		_, _, err := runs.Claim(ctx, "key", "session", &apppb.BridgeTurn{}, func(*diskRun) bool { return true },
			func(ctx context.Context) (*diskRun, Input, error) {
				if err := os.WriteFile(path, []byte("synthetic conversation"), 0o600); err != nil {
					return nil, Input{}, err
				}
				close(entered)
				<-ctx.Done()
				return &diskRun{path: path}, Input{}, nil
			})
		finished <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	runs.CloseSession("session", true)
	if err := <-finished; !errors.Is(err, ErrClosed) {
		t.Fatalf("claim: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("released run retained its conversation: %v", err)
	}
}

// A request retried while it is still being answered waits for it, as
// the requester is told, rather than having another run answer it again.
func TestRetryOfARequestBeingAnsweredIsBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runs := &Runs[*diskRun]{Max: 4}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "synthetic"}}}}
	starts := 0
	start := func(context.Context) (*diskRun, Input, error) {
		starts++
		return &diskRun{path: filepath.Join(t.TempDir(), "run")}, Input{}, nil
	}
	fits := func(*diskRun) bool { return true }
	first, _, err := runs.Claim(ctx, "group", "session", turn, fits, start)
	if err != nil {
		t.Fatal(err)
	}
	var refused *Refusal
	if _, _, err := runs.Claim(ctx, "group", "session", turn, fits, start); !errors.As(err, &refused) ||
		refused.Kind != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY || starts != 1 {
		t.Fatalf("retry: %v, %d runs started", err, starts)
	}
	// Another conversation of the group is answered beside it.
	other := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "another"}}}}
	if _, _, err := runs.Claim(ctx, "group", "session", other, fits, start); err != nil || starts != 2 {
		t.Fatalf("another conversation: %v, %d runs started", err, starts)
	}
	runs.Release(first, true)
}

// A run started for a conversation says why its own run is gone, not
// why a sibling of its group, another conversation, did not follow.
func TestStartSaysWhyTheConversationsOwnRunIsGone(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	ctx := context.Background()
	runs := &Runs[*diskRun]{Max: 4}
	fits := func(*diskRun) bool { return true }
	claim := func(items ...*apppb.BridgeItem) *diskRun {
		turn := &apppb.BridgeTurn{Items: items}
		r, _, err := runs.Claim(ctx, "group", "session", turn, fits, func(context.Context) (*diskRun, Input, error) {
			r := &diskRun{path: filepath.Join(t.TempDir(), "run")}
			r.Resume(turn)
			return r, Input{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		r.Served(turn, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END)
		return r
	}
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	said := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}
	runs.Release(claim(u("sibling")), true)
	runs.Release(claim(u("own")), false)
	logged.Reset()
	claim(u("own"), said, u("retry"))
	line := logged.String()
	if !strings.Contains(line, "bridge run started") || !strings.Contains(line, "gone=request_failed") || strings.Contains(line, "history_changed") {
		t.Fatalf("start line: %s", line)
	}
	// A conversation whose earlier own item changed says which one, and
	// of what kind, without its content.
	runs.Release(claim(u("a"), said, u("b"), said, u("c")), true)
	logged.Reset()
	claim(u("a"), said, u("edited"), said, u("c"), said, u("d"))
	if line := logged.String(); !strings.Contains(line, "diverged_at=1 diverged_kind=user run_items=3") || strings.Contains(line, "edited") {
		t.Fatalf("start line: %s", line)
	}
}

func TestFollowReasonKeepsUserSteeringSeparateFromToolAnswers(t *testing.T) {
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	call := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "call_1", Name: "Bash", Arguments: `{"command":"ls"}`}}}
	res := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "call_1", Text: "stdout line"}}}
	img := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: []byte("png")}}}

	var c Conversation
	t1 := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("start")}}
	c.Served(t1, []string{"call_1"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)

	t2 := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("start"), call, res, u("user mid-turn steer"), img}}
	in, reason := c.FollowReason(t2)
	if reason != "" {
		t.Fatalf("FollowReason = %q, want empty", reason)
	}
	if got := in.Answers["call_1"].Text; got != "stdout line" {
		t.Fatalf("tool answer contaminated: %q", got)
	}
	if len(in.Answers["call_1"].Images) != 0 {
		t.Fatalf("tool answer gained trailing images: %d", len(in.Answers["call_1"].Images))
	}
	if len(in.Message) != 2 || in.Message[0].Text != "user mid-turn steer" || in.Message[1].Image == nil {
		t.Fatalf("Message = %+v, want [text, image]", in.Message)
	}

	// Engines that cannot steer beside parked calls can fold explicitly.
	in.FoldMessageIntoAnswers(c.Pending())
	if in.Message != nil {
		t.Fatalf("Message not cleared after fold: %+v", in.Message)
	}
	if got := in.Answers["call_1"].Text; got != "stdout line\n\nuser mid-turn steer" {
		t.Fatalf("folded text = %q", got)
	}
	if len(in.Answers["call_1"].Images) != 1 {
		t.Fatalf("folded images = %d, want 1", len(in.Answers["call_1"].Images))
	}
}

type rankedRun struct {
	Conversation
	evictFirst bool
	closed     bool
}

func (r *rankedRun) Conv() *Conversation { return &r.Conversation }
func (r *rankedRun) Alive() bool         { return !r.closed }
func (r *rankedRun) Close()              { r.closed = true }
func (r *rankedRun) EvictFirst() bool    { return r.evictFirst }

func TestEvictionPrefersOneShotAndSideForksOverMultiTurnAndToolWaits(t *testing.T) {
	ctx := context.Background()
	runs := &Runs[*rankedRun]{Max: 3}
	fits := func(*rankedRun) bool { return true }
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	said := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}

	claim := func(group string, items []*apppb.BridgeItem, emitted []string, stop apppb.BridgeStopReason, ef bool) *rankedRun {
		turn := &apppb.BridgeTurn{Items: items}
		r, _, err := runs.Claim(ctx, group, "s", turn, fits, func(context.Context) (*rankedRun, Input, error) {
			r := &rankedRun{evictFirst: ef}
			r.Resume(turn)
			return r, Input{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		r.Served(turn, emitted, stop)
		runs.Release(r, true)
		return r
	}

	// Fill pool with: oldest multi-turn idle, older tool-waiting, newest one-shot single-turn.
	multi := claim("g-multi", []*apppb.BridgeItem{u("t1"), said, u("t2")}, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	waiting := claim("g-wait", []*apppb.BridgeItem{u("w1")}, []string{"call_1"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, false)
	oneShot := claim("g-oneshot", []*apppb.BridgeItem{u("check")}, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)

	// A new run must evict the newer one-shot run, leaving multi-turn and tool-waiting intact.
	sideFork := claim("g-fork", []*apppb.BridgeItem{u("t1"), said, u("fork")}, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, true)
	if !oneShot.closed || multi.closed || waiting.closed {
		t.Fatalf("eviction picked wrong run: oneShot=%v multi=%v waiting=%v", oneShot.closed, multi.closed, waiting.closed)
	}

	// Next new run must evict the EvictFirst side fork before the older multi-turn or tool-waiting run.
	claim("g-another", []*apppb.BridgeItem{u("other")}, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	if !sideFork.closed || multi.closed || waiting.closed {
		t.Fatalf("side fork not evicted first: sideFork=%v multi=%v waiting=%v", sideFork.closed, multi.closed, waiting.closed)
	}
}
