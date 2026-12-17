package bridgeconv

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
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

// A turn an Exit can never continue, each run it starts waiting on calls
// the next request does not continue, fails after a few runs rather than
// starting one for every call of an agent's loop.
func TestExitBoundsRunsStartedWithinATurn(t *testing.T) {
	ctx := context.Background()
	for _, exit := range []bool{true, false} {
		runs := &Runs[*diskRun]{Max: 8, Exit: exit}
		turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "synthetic"}}}}
		refusedAt := 0
		for i := 1; i <= maxRebuilds+2 && refusedAt == 0; i++ {
			// Never fits: as a run the next request cannot continue.
			r, _, err := runs.Claim(ctx, "group", "session", turn, func(*diskRun) bool { return false },
				func(context.Context) (*diskRun, Input, error) {
					return &diskRun{path: filepath.Join(t.TempDir(), "run")}, Input{}, nil
				})
			var refused *Refusal
			if errors.As(err, &refused) {
				refusedAt = i
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			r.Served(turn, []string{"call"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
			runs.Release(r, true)
		}
		if exit && refusedAt != maxRebuilds+2 || !exit && refusedAt != 0 {
			t.Fatalf("exit %t: refused at request %d", exit, refusedAt)
		}
	}
}

// A session's second turn with a tool call, resumed from a kept snapshot,
// continues the run waiting on that call: no new run for each result.
func TestResumedTurnFollowsItsOwnToolCalls(t *testing.T) {
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	call := func(id string) *apppb.BridgeItem {
		return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: id, Name: "Bash"}}}
	}
	result := func(id string) *apppb.BridgeItem {
		return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: id, Text: "host=synthetic"}}}
	}
	said := func(s string) *apppb.BridgeItem {
		return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: s}}
	}
	first := []*apppb.BridgeItem{u("print"), call("toolu_1"), result("toolu_1"), said("done")}
	// After a restart, the second turn starts its run from what was kept.
	var c Conversation
	turn := &apppb.BridgeTurn{Items: append(slices.Clone(first), u("again"))}
	if _, _, ok := c.Resume(turn); !ok {
		t.Fatal("resume")
	}
	c.Served(turn, []string{"toolu_2"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
	next := &apppb.BridgeTurn{Items: append(slices.Clone(turn.Items), call("toolu_2"), result("toolu_2"))}
	if _, why := c.FollowReason(next); why != "" {
		t.Fatalf("the tool's result did not continue the run: %s", why)
	}
}
