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
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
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

func TestConversationResendsDistinguishesDroppedToolUseFromSideQuery(t *testing.T) {
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	said := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}
	call1 := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "call_1", Name: "echo", Arguments: `{}`}}}
	res1 := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "call_1", Text: "out"}}}

	var c Conversation
	t1 := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first")}}
	c.Served(t1, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END)

	t2 := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first"), said, u("run tool")}}
	c.Served(t2, []string{"call_1"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)

	// Exact resend of the request whose tool_use response was lost.
	if !c.Resends(RequestDigest(t2)) {
		t.Fatal("exact resend of pending tool_use turn not recognized")
	}
	// Side query branching off the same prefix with a different prompt.
	side := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first"), said, u("side check")}}
	if c.Resends(RequestDigest(side)) {
		t.Fatal("side query misclassified as resend")
	}
	// Query adding another user message after the pending prompt.
	extra := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first"), said, u("run tool"), u("extra")}}
	if c.Resends(RequestDigest(extra)) {
		t.Fatal("query with appended user message misclassified as resend")
	}
	// Invalid turn with no user/result tail must not match.
	noTail := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first"), said, u("run tool"), said}}
	if c.Resends(RequestDigest(noTail)) {
		t.Fatal("turn without trailing input misclassified as resend")
	}

	// Tool-result turn that emitted a second tool call, then resent.
	t3 := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{u("first"), said, u("run tool"), call1, res1}}
	c.Served(t3, []string{"call_2"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
	if !c.Resends(RequestDigest(t3)) {
		t.Fatal("exact resend of tool-result turn not recognized")
	}
	wrongCall := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{
		u("first"), said, u("run tool"),
		{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "call_other", Name: "echo", Arguments: `{}`}}},
		res1,
	}}
	if c.Resends(RequestDigest(wrongCall)) {
		t.Fatal("turn with different prior call ID misclassified as resend")
	}
}

func TestRestoreClonesStateSlicesAcrossForks(t *testing.T) {
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	said := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}
	call := func(id string) *apppb.BridgeItem {
		return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: id, Name: "echo", Arguments: `{}`}}}
	}
	res := func(id, text string) *apppb.BridgeItem {
		return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: id, Text: text}}}
	}

	base := []*apppb.BridgeItem{u("first"), call("call_0"), res("call_0", "r0"), said}
	calls := make([]string, 1, 2)
	calls[0] = "call_0"
	shared := State{Digest: Digest(base), Calls: calls}

	// Sequential: restoring the same state twice with spare Calls capacity must
	// not let fork B overwrite fork A's appended tool-call ID.
	forkA := Restore(shared)
	forkB := Restore(shared)

	turnA := &apppb.BridgeTurn{Items: append(slices.Clone(base), u("fork a"))}
	turnB := &apppb.BridgeTurn{Items: append(slices.Clone(base), u("fork b"))}
	if _, reason := forkA.FollowReason(turnA); reason != "" {
		t.Fatalf("forkA FollowReason = %q, want empty", reason)
	}
	emittedA := []string{"call_a"}
	forkA.Served(turnA, emittedA, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
	emittedA[0] = "mutated_a"

	if _, reason := forkB.FollowReason(turnB); reason != "" {
		t.Fatalf("forkB FollowReason = %q, want empty", reason)
	}
	forkB.Served(turnB, []string{"call_b"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)

	contA := &apppb.BridgeTurn{Items: append(slices.Clone(turnA.Items), call("call_a"), res("call_a", "ans_a"))}
	if inA, reason := forkA.FollowReason(contA); reason != "" || inA.Answers["call_a"].Text != "ans_a" {
		t.Fatalf("forkA continuation failed: reason=%q answers=%+v", reason, inA.Answers)
	}
	contB := &apppb.BridgeTurn{Items: append(slices.Clone(turnB.Items), call("call_b"), res("call_b", "ans_b"))}
	if inB, reason := forkB.FollowReason(contB); reason != "" || inB.Answers["call_b"].Text != "ans_b" {
		t.Fatalf("forkB continuation failed: reason=%q answers=%+v", reason, inB.Answers)
	}
	if calls[:2][1] != "" {
		t.Fatalf("shared Calls spare slot overwritten with %q", calls[:2][1])
	}

	// Restored Pending must also be isolated from subsequent mutations to State.
	pending := make([]string, 1, 2)
	pending[0] = "call_0"
	withPending := Restore(State{Digest: Digest(base), Calls: calls, Pending: pending})
	pending[0] = "mutated_pending"
	if got := withPending.Pending(); len(got) != 1 || got[0] != "call_0" {
		t.Fatalf("restored Pending aliased input slice: %v", got)
	}

	// Concurrent: two goroutines restoring and serving from the same State with
	// spare Calls capacity must be race-free.
	for range 20 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan string, 2)
		runFork := func(turn *apppb.BridgeTurn, id, ans string) {
			defer wg.Done()
			<-start
			c := Restore(shared)
			if _, reason := c.FollowReason(turn); reason != "" {
				errs <- "initial: " + reason
				return
			}
			c.Served(turn, []string{id}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
			cont := &apppb.BridgeTurn{Items: append(slices.Clone(turn.Items), call(id), res(id, ans))}
			if in, reason := c.FollowReason(cont); reason != "" || in.Answers[id].Text != ans {
				errs <- "cont " + id + ": " + reason
			}
		}
		wg.Add(2)
		go runFork(turnA, "call_a", "ans_a")
		go runFork(turnB, "call_b", "ans_b")
		close(start)
		wg.Wait()
		close(errs)
		for msg := range errs {
			t.Fatal(msg)
		}
	}
}

func TestEvictionPrefersOneShotAndSideForksOverMultiTurnAndToolWaits(t *testing.T) {
	ctx := context.Background()
	runs := &Runs[*rankedRun]{Max: 4}
	fits := func(*rankedRun) bool { return true }
	u := func(s string) *apppb.BridgeItem { return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}} }
	said := &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}
	tools := []*apppb.BridgeTool{{Name: "echo", Schema: `{"type":"object"}`}}

	claim := func(group string, items []*apppb.BridgeItem, offered []*apppb.BridgeTool, emitted []string, stop apppb.BridgeStopReason, ef bool) *rankedRun {
		turn := &apppb.BridgeTurn{Items: items, Tools: offered}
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

	// Fill pool (oldest to newest):
	// 1. tool-waiting run (rank 3)
	// 2. brand-new main conversation after 1st answer with tools (rank 2)
	// 3. brand-new main conversation after 1st answer without tools / one-shot (rank 1)
	// 4. newest side fork (rank 0)
	waiting := claim("g-wait", []*apppb.BridgeItem{u("w1")}, tools, []string{"call_1"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, false)
	freshMain := claim("g-fresh-main", []*apppb.BridgeItem{u("hello")}, tools, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	freshPlain := claim("g-fresh-plain", []*apppb.BridgeItem{u("plain hello")}, nil, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	sideFork := claim("g-fork", []*apppb.BridgeItem{u("t1"), said, u("fork")}, tools, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, true)

	// Side fork (rank 0) must be evicted BEFORE older fresh plain-text main conversation (rank 1).
	oneShot := claim("g-oneshot", []*apppb.BridgeItem{u("title")}, nil, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	if !sideFork.closed || freshPlain.closed || freshMain.closed || waiting.closed {
		t.Fatalf("side fork not evicted before fresh conversations: sideFork=%v freshPlain=%v freshMain=%v waiting=%v",
			sideFork.closed, freshPlain.closed, freshMain.closed, waiting.closed)
	}

	// Next eviction picks older tool-less single-turn run (rank 1) before fresh tool-equipped main conversation (rank 2).
	multi := claim("g-multi", []*apppb.BridgeItem{u("t1"), said, u("t2")}, tools, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	if !freshPlain.closed || oneShot.closed || freshMain.closed || waiting.closed {
		t.Fatalf("oldest rank-1 run not evicted first: freshPlain=%v oneShot=%v freshMain=%v waiting=%v",
			freshPlain.closed, oneShot.closed, freshMain.closed, waiting.closed)
	}

	// Next eviction picks the newer tool-less one-shot (rank 1) before older freshMain (rank 2), multi (rank 2), or waiting (rank 3).
	claim("g-another", []*apppb.BridgeItem{u("t1"), said, u("t3")}, tools, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	if !oneShot.closed || freshMain.closed || multi.closed || waiting.closed {
		t.Fatalf("one-shot not evicted before freshMain/multi/waiting: oneShot=%v freshMain=%v multi=%v waiting=%v",
			oneShot.closed, freshMain.closed, multi.closed, waiting.closed)
	}

	// Next eviction picks older freshMain (rank 2) over newer multi (rank 2) and older waiting (rank 3).
	claim("g-last", []*apppb.BridgeItem{u("t1"), said, u("t4")}, tools, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, false)
	if !freshMain.closed || multi.closed || waiting.closed {
		t.Fatalf("oldest rank-2 run not evicted before waiting: freshMain=%v multi=%v waiting=%v",
			freshMain.closed, multi.closed, waiting.closed)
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
