package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func newKeptTestAgent(t *testing.T) *Agent {
	t.Helper()
	a := &Agent{Engine: filepath.Join(t.TempDir(), "engine"), Projects: filepath.Join(t.TempDir(), "projects")}
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	if err := a.nativeAccountChanged("synthetic-account"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// registerSyntheticKeptRun creates a kept run directory, writes its transcript
// file, registers the run in a.kept and a.bridgeRuns(), and leaves it idle.
func registerSyntheticKeptRun(t *testing.T, a *Agent, group, settings string, turn1, turn2 *apppb.BridgeTurn, emitted2 []string, stop2 apppb.BridgeStopReason, prefix1, suffix2 []byte) (*run, point) {
	t.Helper()
	k := &keptRun{
		ID:       newID(),
		Group:    group,
		Settings: settings,
		Account:  "synthetic-account",
		Provider: "synthetic-provider",
		Model:    "claude-fake",
		Used:     time.Now(),
		Ready:    true,
		active:   true,
	}
	a.mu.Lock()
	a.kept[k.ID] = k
	a.mu.Unlock()

	r := &run{
		kept:       k,
		settings:   settings,
		model:      k.Model,
		retryOwner: a,
		retryKey:   derived("synthetic retry", group),
	}
	if err := a.holdKept(r); err != nil {
		t.Fatal(err)
	}
	full := append(bytes.Clone(prefix1), suffix2...)
	if err := os.WriteFile(filepath.Join(r.project, r.claude+".jsonl"), full, 0o600); err != nil {
		t.Fatal(err)
	}

	r.conv.Served(turn1, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END)
	pt1 := point{
		state:    r.conv.State(),
		settings: settings,
		size:     len(prefix1),
		digest:   sha256.Sum256(prefix1),
	}
	r.points = append(r.points, pt1)

	if turn2 != nil {
		r.conv.Served(turn2, emitted2, stop2)
		pt2 := point{
			state:    r.conv.State(),
			settings: settings,
			size:     len(full),
			digest:   sha256.Sum256(full),
		}
		r.points = append(r.points, pt2)
	}
	k.State = r.conv.State()

	claimed, _, err := a.bridgeRuns().Claim(context.Background(), group, "session-a", turn1,
		func(*run) bool { return false },
		func(context.Context) (*run, bridgeconv.Input, error) { return r, bridgeconv.Input{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	a.bridgeRuns().Release(claimed, true)
	return claimed, pt1
}

// Concurrent fork() and branch() + rewrite of <keptID>.jsonl must never pair
// an old checkpoint state with truncated or rewritten transcript bytes.
func TestForkAndBranchTranscriptRewriteRace(t *testing.T) {
	a := newKeptTestAgent(t)
	turn1 := &apppb.BridgeTurn{Conversation: "race", System: "SYS", Model: "claude-fake", Items: []*apppb.BridgeItem{user("first")}}
	turn2 := &apppb.BridgeTurn{Conversation: "race", System: "SYS", Model: "claude-fake", Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("second")}}
	sideTurn := &apppb.BridgeTurn{Conversation: "race", System: "SYS", Model: "claude-fake", Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("side check")}}
	settings := bridgeconv.Settings(turn1)

	for iter := range 60 {
		group := fmt.Sprintf("race-group-%d", iter)
		prefix1 := []byte(fmt.Sprintf("synthetic record 1 iter %d\n", iter))
		suffix2 := []byte(fmt.Sprintf("synthetic record 2 iter %d\n", iter))
		r, pt1 := registerSyntheticKeptRun(t, a, group, settings, turn1, turn2, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, prefix1, suffix2)
		transcriptPath := filepath.Join(r.project, r.claude+".jsonl")

		start := make(chan struct{})
		var wg sync.WaitGroup
		var gotFork *sideFork
		var gotBranch *keptRun

		wg.Go(func() {
			<-start
			gotFork = a.fork(group, "", settings, sideTurn)
		})
		wg.Go(func() {
			<-start
			gotBranch = a.branch(group, "", settings, turn2)
			if gotBranch != nil {
				// Simulate launchRun immediately truncating and rewriting <keptID>.jsonl
				// with different/shorter bytes as soon as branch() returns.
				_ = os.WriteFile(transcriptPath, []byte("rewritten\n"), 0o600)
			}
		})
		close(start)
		wg.Wait()

		if gotFork != nil {
			if len(gotFork.data) != pt1.size || sha256.Sum256(gotFork.data) != pt1.digest {
				t.Fatalf("iter %d: fork read mismatched transcript: got %q, want %q", iter, gotFork.data, prefix1)
			}
			a.releaseKeptRef(gotFork.keptID)
		}
		if gotBranch != nil {
			if len(gotBranch.data) != pt1.size || sha256.Sum256(gotBranch.data) != pt1.digest {
				t.Fatalf("iter %d: branch read mismatched transcript: got %q, want %q", iter, gotBranch.data, prefix1)
			}
			a.releaseKeptRef(gotBranch.ID)
		}
	}

	a.mu.Lock()
	leakedRefs := len(a.keptRefs)
	leakedKept := len(a.kept)
	a.mu.Unlock()
	if leakedRefs != 0 || leakedKept != 0 {
		t.Fatalf("leaked kept state after race: keptRefs=%d kept=%d", leakedRefs, leakedKept)
	}

	// Tampering with transcript bytes on disk (same length, different content)
	// must be rejected by both fork() and branch().
	group := "tamper-group"
	prefix1 := []byte("synthetic record original\n")
	suffix2 := []byte("synthetic record second\n")
	r, _ := registerSyntheticKeptRun(t, a, group, settings, turn1, turn2, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, prefix1, suffix2)
	tampered := bytes.ReplaceAll(append(bytes.Clone(prefix1), suffix2...), []byte("original"), []byte("TAMPERED"))
	if err := os.WriteFile(filepath.Join(r.project, r.claude+".jsonl"), tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if f := a.fork(group, "", settings, sideTurn); f != nil {
		a.releaseKeptRef(f.keptID)
		t.Fatal("fork accepted tampered transcript")
	}
	if b := a.branch(group, "", settings, turn2); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatal("branch accepted tampered transcript")
	}
}

// A resend of a request whose tool_use response was lost must take back the
// dead pending run (preserving its kept session and avoiding an orphan), while
// side queries and different-settings queries must leave the live tool-waiting
// run intact and fork non-destructively.
func TestBranchTakesBackPendingRunOnResendAndForksSideQuery(t *testing.T) {
	a := newKeptTestAgent(t)
	turn1 := &apppb.BridgeTurn{Conversation: "pending-resend", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first")}}
	turn2 := &apppb.BridgeTurn{Conversation: "pending-resend", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("run the tool")}}
	sideTurn := &apppb.BridgeTurn{Conversation: "pending-resend", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("side check")}}
	diffSettingsTurn := &apppb.BridgeTurn{Conversation: "pending-resend", System: "SYS", Model: "claude-fake", Items: turn2.Items}
	settings := bridgeconv.Settings(turn1)

	prefix1 := []byte("synthetic record first\n")
	suffix2 := []byte("synthetic record second\n")
	r, pt1 := registerSyntheticKeptRun(t, a, "g-pending", settings, turn1, turn2, []string{"toolu_01"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, prefix1, suffix2)
	origID := r.kept.ID

	// Side query must NOT take back the pending run, and must fork cleanly.
	if b := a.branch("g-pending", "", settings, sideTurn); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatal("branch killed live tool-waiting run for side query")
	}
	f := a.fork("g-pending", "", settings, sideTurn)
	if f == nil || f.keptID != origID || !bytes.Equal(f.data, prefix1) {
		t.Fatalf("fork failed on live tool-waiting run: %+v", f)
	}
	a.releaseKeptRef(f.keptID)

	// Same items with different settings (e.g. no tools) must also leave the pending run alive.
	if b := a.branch("g-pending", "", bridgeconv.Settings(diffSettingsTurn), diffSettingsTurn); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatal("branch killed live tool-waiting run for different-settings request")
	}

	// Exact resend of Turn 2 must take back the dead pending run to pt1 and end it.
	branched := a.branch("g-pending", "", settings, turn2)
	if branched == nil {
		t.Fatal("branch did not take back pending run on exact resend")
	}
	if branched.ID != origID || branched.State.Digest != pt1.state.Digest || !bytes.Equal(branched.data, prefix1) {
		t.Fatalf("branched kept run mismatch: id=%s want=%s data=%q", branched.ID, origID, branched.data)
	}
	if a.bridgeRuns().Peek("g-pending", func(*run, string, bool) bool { return true }) {
		t.Fatal("dead pending run remained parked in pool after resend")
	}
	a.releaseKeptRef(branched.ID)

	// First-turn pending run (no earlier stop to rewind to): exact resend must
	// still discard the dead pending run so it is not orphaned for keptTTL.
	firstToolTurn := &apppb.BridgeTurn{Conversation: "first-tool", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("use tool immediately")}}
	firstSettings := bridgeconv.Settings(firstToolTurn)
	k1 := &keptRun{ID: newID(), Group: "g-first", Settings: firstSettings, Account: "synthetic-account", Provider: "synthetic-provider", Model: "claude-fake", Used: time.Now(), Ready: true, active: true}
	a.mu.Lock()
	a.kept[k1.ID] = k1
	a.mu.Unlock()
	r1 := &run{kept: k1, settings: firstSettings, model: k1.Model, retryOwner: a}
	if err := a.holdKept(r1); err != nil {
		t.Fatal(err)
	}
	r1.conv.Served(firstToolTurn, []string{"toolu_first"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
	ptOnly := point{state: r1.conv.State(), settings: firstSettings, size: len(suffix2), digest: sha256.Sum256(suffix2)}
	r1.points = []point{ptOnly}
	claimed1, _, err := a.bridgeRuns().Claim(context.Background(), "g-first", "session-a", firstToolTurn,
		func(*run) bool { return false },
		func(context.Context) (*run, bridgeconv.Input, error) { return r1, bridgeconv.Input{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	a.bridgeRuns().Release(claimed1, true)

	if b := a.branch("g-first", "", firstSettings, firstToolTurn); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatalf("unexpected rewind on first turn with no earlier stop: %+v", b)
	}
	if a.bridgeRuns().Peek("g-first", func(*run, string, bool) bool { return true }) {
		t.Fatal("first-turn dead pending run remained orphaned after resend")
	}
}

// Closing a side fork must not delete its still-live parent's retry-replay file.
func TestHoldForkCleanupPreservesParentRetryReplay(t *testing.T) {
	a := newKeptTestAgent(t)
	turn1 := &apppb.BridgeTurn{Conversation: "retry-keep", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first")}}
	turn2 := &apppb.BridgeTurn{Conversation: "retry-keep", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("second")}}
	sideTurn := &apppb.BridgeTurn{Conversation: "retry-keep", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("side")}}
	settings := bridgeconv.Settings(turn1)

	prefix1 := []byte("synthetic record first\n")
	suffix2 := []byte("synthetic record second\n")
	parent, _ := registerSyntheticKeptRun(t, a, "g-retry", settings, turn1, turn2, []string{"toolu_01"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, prefix1, suffix2)

	if err := a.saveRetryPoint(parent.retryKey, syntheticRetry("turn1")); err != nil {
		t.Fatal(err)
	}
	if len(a.retryPoints(parent.retryKey)) != 1 {
		t.Fatal("parent retry point not saved")
	}

	fork := a.fork("g-retry", "", settings, sideTurn)
	if fork == nil {
		t.Fatal("fork returned nil")
	}
	forkRun := &run{forkKeptID: fork.keptID, retryOwner: a}
	a.holdFork(forkRun, fork)
	if forkRun.retryKey != "" {
		t.Fatalf("fork inherited retryKey %q", forkRun.retryKey)
	}
	if err := a.saveRetryPoint(forkRun.retryKey, retryPoint{Anchor: syntheticRetry("turn1").Anchor}); err != nil {
		t.Fatal(err)
	}
	forkRun.close()

	if len(a.retryPoints(parent.retryKey)) != 1 {
		t.Fatal("fork cleanup or saveRetryPoint mutated parent retry-replay metadata")
	}
	if _, err := os.Stat(a.keptStore().dir(parent.kept.ID)); err != nil {
		t.Fatalf("fork cleanup removed live parent kept directory: %v", err)
	}

	// Closing the parent removes its kept directory; closing all runs clears in-memory retries.
	parent.close()
	if _, err := os.Stat(a.keptStore().dir(parent.kept.ID)); !os.IsNotExist(err) {
		t.Fatalf("parent kept directory survived close: %v", err)
	}
	a.closeAllRuns()
	if len(a.retryPoints(parent.retryKey)) != 0 {
		t.Fatal("closeAllRuns did not clear retry-replay metadata")
	}
}

// Deferred-removal kept directories held by keptRefs must remain in a.kept for
// openNative exclusion and maxKept/maxKeptBytes accounting, and trimKept must
// drop idle side forks pinning them when over budget.
func TestKeptRefRetentionAccountingAndTrim(t *testing.T) {
	a := newKeptTestAgent(t)
	turn1 := &apppb.BridgeTurn{Conversation: "ret", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first")}}
	turn2 := &apppb.BridgeTurn{Conversation: "ret", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("second")}}
	sideTurn := &apppb.BridgeTurn{Conversation: "ret", System: "SYS", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("side")}}
	settings := bridgeconv.Settings(turn1)

	prefix1 := []byte("synthetic record first\n")
	suffix2 := []byte("synthetic record second\n")
	parent, _ := registerSyntheticKeptRun(t, a, "g-ret", settings, turn1, turn2, []string{"toolu_01"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, prefix1, suffix2)
	parentID := parent.kept.ID

	fork := a.fork("g-ret", "", settings, sideTurn)
	if fork == nil {
		t.Fatal("fork returned nil")
	}
	forkRun := &run{forkKeptID: fork.keptID, retryOwner: a}
	a.holdFork(forkRun, fork)
	// Put forkRun into the pool while parent is removed.
	a.bridgeRuns().Drop("test_close_parent", func(r *run) bool { return r == parent })

	// Parent closed while fork still holds keptRefs[parentID] == 1:
	// entry must remain in a.kept (marked removed) and stay on disk.
	a.mu.Lock()
	k := a.kept[parentID]
	refs := a.keptRefs[parentID]
	keyID := sha256.Sum256(a.nativeKey)
	b := nativeBinding{
		Ver: 2, ID: parentID, Group: "g-ret", Account: "synthetic-account", Provider: "synthetic-provider",
		Model: "claude-fake", Settings: settings, Agent: "claude",
		Work: "kept/" + parentID + "/work", KeyID: hex.EncodeToString(keyID[:]),
		Stop: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, State: bridgeconv.State{Digest: "d"},
		Digest: sha256.Sum256(prefix1), Used: time.Now(),
	}
	rawBinding, _ := json.Marshal(b)
	blob := &apppb.BridgeNative{Data: prefix1, Binding: rawBinding, Mac: a.nativeMAC(rawBinding)}
	_, openWhy := a.openNative(blob, b.Group, b.Account, b.Settings, b.Model, b.Provider, b.GrantID)
	a.mu.Unlock()
	if k == nil || !k.removed || k.active || refs != 1 {
		t.Fatalf("deferred kept entry state: k=%+v refs=%d", k, refs)
	}
	if openWhy != "live" {
		t.Fatalf("openNative reason = %q, want live while fork holds ref", openWhy)
	}
	if _, err := os.Stat(a.keptStore().dir(parentID)); err != nil {
		t.Fatalf("referenced kept dir removed early: %v", err)
	}

	// Add maxKept dormant unreferenced entries (making total maxKept + 1 with parentID).
	// sweepKept must count parentID toward maxKept and evict 1 dormant entry while
	// keeping parentID alive until its fork releases the ref.
	a.mu.Lock()
	baseTime := time.Now()
	for i := range maxKept {
		id := newID()
		a.kept[id] = &keptRun{ID: id, Used: baseTime.Add(time.Duration(i) * time.Millisecond)}
	}
	a.sweepKept(time.Now())
	keptAfterSweep := len(a.kept)
	stillTracked := a.kept[parentID] != nil
	a.mu.Unlock()
	if keptAfterSweep != maxKept || !stillTracked {
		t.Fatalf("sweepKept accounting: len=%d (want %d), stillTracked=%v", keptAfterSweep, maxKept, stillTracked)
	}

	// Now register forkRun in the pool and add an extra active entry so len(a.kept) == maxKept + 1
	// with no dormant unreferenced entries left. trimKept must drop the idle forkRun,
	// reclaiming the deferred-removal parentID directory and entry!
	claimedFork, _, err := a.bridgeRuns().Claim(context.Background(), "g-ret", "session-a", sideTurn,
		func(*run) bool { return false },
		func(context.Context) (*run, bridgeconv.Input, error) { return forkRun, bridgeconv.Input{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	a.bridgeRuns().Release(claimedFork, true)

	a.mu.Lock()
	// Mark the other maxKept-1 entries active so only parentID (removed) can be trimmed.
	for id, entry := range a.kept {
		if id != parentID {
			entry.active = true
		}
	}
	extraID := newID()
	a.kept[extraID] = &keptRun{ID: extraID, Used: time.Now().Add(time.Second), active: true}
	a.mu.Unlock()

	a.trimKept()

	a.mu.Lock()
	_, parentStillPresent := a.kept[parentID]
	parentRefs := a.keptRefs[parentID]
	finalLen := len(a.kept)
	a.mu.Unlock()
	if parentStillPresent || parentRefs != 0 || finalLen != maxKept {
		t.Fatalf("trimKept did not reclaim deferred entry via idle fork: present=%v refs=%d len=%d", parentStillPresent, parentRefs, finalLen)
	}
	if _, err := os.Stat(a.keptStore().dir(parentID)); !os.IsNotExist(err) {
		t.Fatalf("reclaimed kept dir still on disk: %v", err)
	}
}

// When a side fork returns tool_use and the requester loses that response and
// resends the identical query while the parent kept run is still parked, the
// stranded pending side fork must be discarded before re-forking so only one
// pending fork and one parent directory reference remain.
func TestSideForkPendingResendDiscardsStrandedFork(t *testing.T) {
	a := newEngine(t)
	a.probed = &probeResult{account: &apppb.AgentAccount{Email: "synthetic@example.test"}}

	turn1 := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        []*apppb.BridgeItem{user("first")},
	}
	ans1 := serve(t, a, turn1)
	if ans1.err != nil || ans1.text != "message 1" {
		t.Fatalf("turn1 failed: %+v", ans1)
	}

	group := bridgeconv.Group(callerA.Node, callerA.Session, providerKey(nil)+"\x00"+a.nativeIdentity(), turn1)
	settings := bridgeconv.Settings(turn1)

	var parent *run
	a.bridgeRuns().Peek(group, func(r *run, _ string, _ bool) bool {
		if r.kept != nil {
			parent = r
			return true
		}
		return false
	})
	if parent == nil {
		t.Fatal("parent kept run not found in pool")
	}
	parentID := parent.kept.ID

	// Both waits will have U1,A1,U2,A2,U3. A caller can omit only A2
	// without changing its own messages or any previous call IDs.
	turn1.Items = append(turn1.Items, assistant(ans1.text), user("second"))
	second := serve(t, a, turn1)
	if second.err != nil || second.text != "message 2" {
		t.Fatalf("second turn failed: %+v", second)
	}
	history := append(slices.Clone(turn1.Items), assistant(second.text))

	// Park the parent waiting on a tool call.
	turn2 := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(slices.Clone(history), user("use the tool")),
	}
	ans2 := serve(t, a, turn2)
	if ans2.err != nil || len(ans2.calls) != 1 {
		t.Fatalf("turn2 did not park parent on tool call: %+v", ans2)
	}

	inspectPool := func() (keptCount int, pendingForks []*run, refs int) {
		a.bridgeRuns().Peek(group, func(r *run, _ string, _ bool) bool {
			if r.kept != nil {
				keptCount++
			} else if r.forkKeptID == parentID && len(r.conv.Pending()) != 0 {
				pendingForks = append(pendingForks, r)
			}
			return false
		})
		a.mu.Lock()
		refs = a.keptRefs[parentID]
		a.mu.Unlock()
		return
	}

	// Side query forks off the parked parent and itself returns tool_use.
	sideTurn := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(slices.Clone(history), user("side: use the tool")),
	}
	sideAns1 := serve(t, a, sideTurn)
	if sideAns1.err != nil || len(sideAns1.calls) != 1 {
		t.Fatalf("first side fork did not return tool call: %+v", sideAns1)
	}
	keptCount, pendingForks, refs := inspectPool()
	if keptCount != 1 || len(pendingForks) != 1 || refs != 1 {
		t.Fatalf("after first side fork: kept=%d pendingForks=%d refs=%d, want 1/1/1", keptCount, len(pendingForks), refs)
	}
	fork1 := pendingForks[0]

	// Non-resend queries (different prompt or different settings) must leave the
	// pending side fork alive.
	otherSide := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(slices.Clone(history), user("different side query")),
	}
	diffSettingsSide := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Items:        sideTurn.Items,
	}
	if b := a.branch(group, "", settings, otherSide); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatal("branch took back a run for a non-resend side query")
	}
	if b := a.branch(group, "", bridgeconv.Settings(diffSettingsSide), diffSettingsSide); b != nil {
		a.releaseKeptRef(b.ID)
		t.Fatal("branch took back a run for a different-settings query")
	}
	if _, pf, r := inspectPool(); len(pf) != 1 || pf[0] != fork1 || r != 1 {
		t.Fatalf("non-resend branch disturbed pending side fork: forks=%d refs=%d", len(pf), r)
	}

	// Resend the identical side query twice while the parent remains parked:
	// each resend must discard the previous stranded side fork before re-forking,
	// leaving only one pending fork and one parent directory reference.
	prevFork := fork1
	var latestSideAns answer
	for attempt := 2; attempt <= 3; attempt++ {
		latestSideAns = serve(t, a, sideTurn)
		if latestSideAns.err != nil || len(latestSideAns.calls) != 1 {
			t.Fatalf("resend attempt %d did not return tool call: %+v", attempt, latestSideAns)
		}
		keptCount, pendingForks, refs = inspectPool()
		if keptCount != 1 || len(pendingForks) != 1 || refs != 1 {
			t.Fatalf("after resend attempt %d: kept=%d pendingForks=%d refs=%d, want 1/1/1", attempt, keptCount, len(pendingForks), refs)
		}
		if pendingForks[0] == prevFork {
			t.Fatalf("resend attempt %d did not replace stranded fork", attempt)
		}
		if prevFork.Alive() {
			t.Fatalf("resend attempt %d left previous side fork process alive", attempt)
		}
		prevFork = pendingForks[0]
	}

	// Omitting A2 rolls the request back a turn. It must leave both
	// the parked parent and the current fork able to receive results.
	for _, pending := range []*apppb.BridgeTurn{turn2, sideTurn} {
		rollback := proto.CloneOf(pending)
		rollback.Items = slices.Delete(rollback.Items, 3, 4)
		if a.branch(group, "", settings, rollback) != nil || !parent.Alive() || !prevFork.Alive() {
			t.Fatal("partial history rollback took a waiting run")
		}
	}

	// Both the latest pending side fork and the parked parent must still answer
	// their tool results on their live processes.
	sideCont := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(slices.Clone(sideTurn.Items), call(latestSideAns.calls[0]), result(latestSideAns.calls[0].Id, "side-ok")),
	}
	if got := serve(t, a, sideCont); got.err != nil || got.text != "got side-ok" || !prevFork.Alive() || len(prevFork.conv.Pending()) != 0 {
		t.Fatalf("latest side fork continuation failed: %+v", got)
	}
	// If dropping just the idle fork gets below the budget, its parked
	// parent must still be able to receive the result on the same run.
	if err := os.Truncate(filepath.Join(prevFork.project, prevFork.claude+".jsonl"), maxKeptBytes); err != nil {
		t.Fatal(err)
	}
	a.trimKept()
	if prevFork.Alive() || !parent.Alive() {
		t.Fatal("trimming should end only the idle fork")
	}
	mainCont := &apppb.BridgeTurn{
		Conversation: "side-fork-resend",
		System:       "SYS",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(slices.Clone(turn2.Items), call(ans2.calls[0]), result(ans2.calls[0].Id, "main-ok")),
	}
	if got := serve(t, a, mainCont); got.err != nil || got.text != "got main-ok" || !parent.Alive() || len(parent.conv.Pending()) != 0 {
		t.Fatalf("parked parent continuation failed: %+v", got)
	}

	a.Close()
	a.mu.Lock()
	leakedRefs := len(a.keptRefs)
	leakedKept := len(a.kept)
	a.mu.Unlock()
	if leakedRefs != 0 || leakedKept != 0 {
		t.Fatalf("leaked kept state after close: keptRefs=%d kept=%d", leakedRefs, leakedKept)
	}
}
