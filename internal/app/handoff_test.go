package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type handoffAgent struct {
	dir string

	mu            sync.Mutex
	seq           int
	seenPrompts   []string
	nextHandoff   bool
	failRollback  bool
	lostTrackNext bool
	clearNext     bool
	blockFirst    chan struct{}
	firstStarted  chan struct{}
	afterBind     chan struct{}
	beforeResolve chan struct{}
	trailPartial  bool
}

func (a *handoffAgent) Permissions() []*apppb.PermissionLevel { return gateLevels }
func (a *handoffAgent) Forks()                                {}
func (a *handoffAgent) PrepareRewind(SessionRef) error        { return nil }
func (a *handoffAgent) Reattach(context.Context, SessionRef, Output) error {
	return ErrNoTurn
}
func (a *handoffAgent) CheckFork(s SessionRef) error {
	if s.ForkFrom == "" || s.ForkAt == "" {
		return nil
	}
	b, err := os.ReadFile(a.path(s.ForkFrom))
	if err != nil {
		return fmt.Errorf("%w: rollout for %s unavailable: %v", ErrForkPoint, s.ForkFrom, err)
	}
	if !bytes.Contains(b, []byte("\t"+s.ForkAt+"\t")) {
		return fmt.Errorf("%w: item %s is not in current segment %s", ErrForkPoint, s.ForkAt, s.ForkFrom)
	}
	return nil
}
func (a *handoffAgent) History(context.Context, int) ([]Past, error) {
	return nil, nil
}

func (a *handoffAgent) path(native string) string {
	name := native
	if len(name) > 64 {
		sum := sha256.Sum256([]byte(native))
		name = hex.EncodeToString(sum[:16])
	}
	return filepath.Join(a.dir, "native-"+name+".jsonl")
}

func (a *handoffAgent) Transcript(s SessionRef) Transcript {
	if s.Native == "" {
		return Transcript{Path: filepath.Join(a.dir, "empty.jsonl")}
	}
	return Transcript{Path: a.path(s.Native)}
}

func (a *handoffAgent) Project(line []byte) ([]*apppb.Item, error) {
	f := strings.SplitN(string(line), "\t", 3)
	if len(f) != 3 {
		return nil, errors.New("bad line")
	}
	it := &apppb.Item{Id: f[1]}
	switch f[0] {
	case "user":
		it.Kind = &apppb.Item_User{User: &apppb.UserMessage{Text: f[2]}}
	case "agent":
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: f[2]}}
	default:
		return nil, errors.New("bad role")
	}
	return []*apppb.Item{it}, nil
}

func (a *handoffAgent) appendLine(native, line string) error {
	f, err := os.OpenFile(a.path(native), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(line)
	return err
}

func (a *handoffAgent) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	a.mu.Lock()
	a.seq++
	n := a.seq
	handoff := a.nextHandoff
	a.nextHandoff = false
	failRollback := a.failRollback
	a.failRollback = false
	lostTrack := a.lostTrackNext
	a.lostTrackNext = false
	clearNext := a.clearNext
	a.clearNext = false
	block := a.blockFirst
	a.blockFirst = nil
	started := a.firstStarted
	a.firstStarted = nil
	afterBind := a.afterBind
	a.afterBind = nil
	beforeResolve := a.beforeResolve
	a.beforeResolve = nil
	partial := a.trailPartial
	a.trailPartial = false
	a.seenPrompts = append(a.seenPrompts, p.Text)
	a.mu.Unlock()

	if started != nil {
		close(started)
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	native := s.Native
	switch {
	case clearNext:
		native = fmt.Sprintf("cleared-%d", n)
		if err := out.Bind(native); err != nil {
			return err
		}
	case handoff && s.Native != "":
		native = fmt.Sprintf("handoff-%d", n)
		if err := out.(HandoffBinder).BindHandoff(native); err != nil {
			return err
		}
		if afterBind != nil {
			close(afterBind)
		}
		if beforeResolve != nil {
			select {
			case <-beforeResolve:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if failRollback {
			out.Submitted()
			if err := out.(HandoffBinder).RollbackHandoff(s.Native); err != nil {
				return err
			}
			return errors.New("codex: turn/start rejected (-32602)")
		}
		if lostTrack {
			out.Submitted()
			return ErrLostTrack
		}
	case native == "":
		native = fmt.Sprintf("native-%d", n)
		if err := out.Bind(native); err != nil {
			return err
		}
	}
	out.Submitted()
	if err := out.Applied(); err != nil {
		return err
	}
	if err := a.appendLine(native, fmt.Sprintf("user\tu-%d\t%s\n", n, p.Text)); err != nil {
		return err
	}
	if err := a.appendLine(native, fmt.Sprintf("agent\ta-%d\treply:%s\n", n, p.Text)); err != nil {
		return err
	}
	if partial {
		// Unterminated trailing fragment to verify completeLineSize cuts at last '\n'.
		if err := a.appendLine(native, "user\tpartial-no-newline\ttruncated"); err != nil {
			return err
		}
	}
	return nil
}

func readTranscriptTexts(t *testing.T, f *fixture) []string {
	t.Helper()
	page, err := f.app.transcripts.readLog(f.ctx, transcript(sid), 0, 1000, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range page.Entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(b, it); err != nil {
			t.Fatal(err)
		}
		if u := it.GetUser(); u != nil {
			out = append(out, "u:"+u.GetText())
		}
		if ag := it.GetAgent(); ag != nil {
			out = append(out, "a:"+ag.GetText())
		}
	}
	return out
}

func newHandoffFixture(t *testing.T) (*fixture, *handoffAgent) {
	t.Helper()
	ha := &handoffAgent{dir: t.TempDir()}
	f := newFixtureWith(t, func(*gate) Agent { return ha })
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: t.TempDir()})
	return f, ha
}

func waitIdleTurns(t *testing.T, f *fixture, wantTurns int64) *apppb.Session {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if s := f.session(sid); s != nil && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && s.GetTurns() >= wantTurns {
			return s
		}
		select {
		case <-f.ctx.Done():
			t.Fatalf("timed out waiting for %d idle turns (session=%v)", wantTurns, f.session(sid))
		case <-tick.C:
		}
	}
}

func TestProviderHandoffPreservesLocalHistoryQueueAndBoundaries(t *testing.T) {
	f, ha := newHandoffFixture(t)

	// 1. Initial turn on native-1 with a trailing unterminated line to verify
	// completeLineSize aligns strictly to the last newline boundary.
	ha.mu.Lock()
	ha.trailPartial = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "turn-openai-1"})
	s := waitIdleTurns(t, f, 1)
	origNative1 := s.GetNative()
	origBytes1, err := os.ReadFile(ha.path(origNative1))
	if err != nil {
		t.Fatal(err)
	}

	// 2. Round-trip handoffs: openai -> customA -> customB -> openai, with
	// queued follow-up messages arriving during a turn to verify FIFO + exactly-once.
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.blockFirst = make(chan struct{})
	ha.firstStarted = make(chan struct{})
	block, started := ha.blockFirst, ha.firstStarted
	ha.mu.Unlock()

	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "turn-customA-1"})
	<-started
	// Queue two messages while turn-customA-1 is running.
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "queued-1"})
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "queued-2"})
	close(block)
	s = waitIdleTurns(t, f, 4)
	if len(s.GetPriorNatives()) != 1 || s.GetPriorNatives()[0].GetNative() != origNative1 {
		t.Fatalf("prior_natives after first handoff: %v", s.GetPriorNatives())
	}
	wantCutoff := int64(bytes.LastIndexByte(origBytes1, '\n') + 1)
	if got := s.GetPriorNatives()[0].GetSize(); got != wantCutoff {
		t.Fatalf("cutoff = %d, want complete-line offset %d (file size %d)", got, wantCutoff, len(origBytes1))
	}

	// Switch customA -> customB, then customB -> openai.
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "turn-customB-1"})
	waitIdleTurns(t, f, 5)

	ha.mu.Lock()
	ha.nextHandoff = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "turn-openai-2"})
	s = waitIdleTurns(t, f, 6)

	if len(s.GetPriorNatives()) != 3 {
		t.Fatalf("expected 3 prior_natives across round-trip switches, got %d: %v", len(s.GetPriorNatives()), s.GetPriorNatives())
	}

	// Verify strict FIFO exactly-once prompt delivery.
	ha.mu.Lock()
	gotPrompts := slices.Clone(ha.seenPrompts)
	ha.mu.Unlock()
	wantPrompts := []string{"turn-openai-1", "turn-customA-1", "queued-1", "queued-2", "turn-customB-1", "turn-openai-2"}
	if !slices.Equal(gotPrompts, wantPrompts) {
		t.Fatalf("prompts = %v, want %v", gotPrompts, wantPrompts)
	}

	// Simulate restart by forgetting in-memory transcript index and reading back.
	f.app.transcripts.forget(sid)
	gotTexts := readTranscriptTexts(t, f)
	wantTexts := []string{
		"u:turn-openai-1", "a:reply:turn-openai-1",
		"u:turn-customA-1", "a:reply:turn-customA-1",
		"u:queued-1", "a:reply:queued-1",
		"u:queued-2", "a:reply:queued-2",
		"u:turn-customB-1", "a:reply:turn-customB-1",
		"u:turn-openai-2", "a:reply:turn-openai-2",
	}
	if !slices.Equal(gotTexts, wantTexts) {
		t.Fatalf("transcript after restart = %v, want %v", gotTexts, wantTexts)
	}

	// Verify original rollout file was never modified.
	afterBytes1, err := os.ReadFile(ha.path(origNative1))
	if err != nil || !bytes.Equal(afterBytes1, origBytes1) {
		t.Fatalf("original rollout file was modified")
	}

	// 3. Rewind targeting an item from a prior handoff segment is rejected by
	// CheckFork before unbinding Native or mutating session state — including
	// when the current rollout file is missing.
	beforeRewind := f.session(sid)
	f.reject("fork_point", "session.rewind", &apppb.RewindSession{SessionId: sid, At: "u-1"})
	afterRejectedRewind := f.session(sid)
	if afterRejectedRewind.GetNative() != beforeRewind.GetNative() || afterRejectedRewind.GetRewinds() != beforeRewind.GetRewinds() {
		t.Fatalf("rejected rewind mutated session: before=%v after=%v", beforeRewind, afterRejectedRewind)
	}
	curRolloutPath := ha.path(beforeRewind.GetNative())
	curRolloutBytes, err := os.ReadFile(curRolloutPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(curRolloutPath); err != nil {
		t.Fatal(err)
	}
	f.reject("fork_point", "session.rewind", &apppb.RewindSession{SessionId: sid, At: "u-1"})
	afterMissingRewind := f.session(sid)
	if afterMissingRewind.GetNative() != beforeRewind.GetNative() || afterMissingRewind.GetRewinds() != beforeRewind.GetRewinds() ||
		string(f.rows(natives)[pastID("gate", beforeRewind.GetNative())]) != sid {
		t.Fatalf("missing-rollout rewind mutated binding: session=%v natives=%v", afterMissingRewind, f.rows(natives))
	}
	if err := os.WriteFile(curRolloutPath, curRolloutBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Rewind targeting an item in the current segment preserves prior_natives
	// read-only and never modifies files.
	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "u-6"})
	s = f.session(sid)
	if len(s.GetPriorNatives()) != 3 {
		t.Fatalf("rewind with item dropped prior_natives: %v", s.GetPriorNatives())
	}
	afterRewind1, err := os.ReadFile(ha.path(origNative1))
	if err != nil || !bytes.Equal(afterRewind1, origBytes1) {
		t.Fatalf("rewind modified prior rollout file")
	}

	// Rewind to beginning (at == "") clears prior_natives without touching old files.
	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: ""})
	s = f.session(sid)
	if len(s.GetPriorNatives()) != 0 {
		t.Fatalf("rewind to start left prior_natives: %v", s.GetPriorNatives())
	}
	afterRewindAll, err := os.ReadFile(ha.path(origNative1))
	if err != nil || !bytes.Equal(afterRewindAll, origBytes1) {
		t.Fatalf("full rewind modified prior rollout file")
	}

	// 4. Verify prior_natives stays strictly bounded at maxCopied (16) across 20 switches.
	turns := s.GetTurns()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "cap-base"})
	turns++
	waitIdleTurns(t, f, turns)
	for i := range maxCopied + 4 {
		ha.mu.Lock()
		ha.nextHandoff = true
		ha.mu.Unlock()
		f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: fmt.Sprintf("cap-%d", i)})
		turns++
		s = waitIdleTurns(t, f, turns)
	}
	if len(s.GetPriorNatives()) != maxCopied {
		t.Fatalf("prior_natives len = %d, want capped at %d", len(s.GetPriorNatives()), maxCopied)
	}

	// 5. Regular rebind (/clear) clears prior_natives cleanly.
	ha.mu.Lock()
	ha.clearNext = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "after-clear"})
	turns++
	s = waitIdleTurns(t, f, turns)
	if len(s.GetPriorNatives()) != 0 {
		t.Fatalf("/clear rebind did not clear prior_natives: %v", s.GetPriorNatives())
	}
	if got := readTranscriptTexts(t, f); !slices.Equal(got, []string{"u:after-clear", "a:reply:after-clear"}) {
		t.Fatalf("transcript after /clear = %v", got)
	}
}

func TestProviderHandoffRollbackRestoresNativePriorNativesAndQueue(t *testing.T) {
	f, ha := newHandoffFixture(t)

	// Build a session that already has one prior_native entry (native-1 -> handoff-2).
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "first"})
	waitIdleTurns(t, f, 1)

	ha.mu.Lock()
	ha.nextHandoff = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "second"})
	before := waitIdleTurns(t, f, 2)
	wantNative := before.GetNative()
	wantPriors := clonePriorNatives(before.GetPriorNatives())
	if len(wantPriors) != 1 {
		t.Fatalf("expected 1 prior native before rollback test, got %v", wantPriors)
	}

	// Trigger a handoff whose turn/start is explicitly rejected and rolls back,
	// with a follow-up message waiting in the queue.
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.failRollback = true
	ha.blockFirst = make(chan struct{})
	ha.firstStarted = make(chan struct{})
	block, started := ha.blockFirst, ha.firstStarted
	ha.mu.Unlock()

	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "will-reject"})
	<-started
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "stay-queued"})
	close(block)

	after := waitIdleTurns(t, f, 3)
	if after.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected failed turn outcome, got %v", after.GetLastTurn())
	}
	if after.GetNative() != wantNative {
		t.Fatalf("native after rollback = %q, want %q", after.GetNative(), wantNative)
	}
	if len(after.GetPriorNatives()) != len(wantPriors) || after.GetPriorNatives()[0].GetNative() != wantPriors[0].GetNative() || after.GetPriorNatives()[0].GetSize() != wantPriors[0].GetSize() {
		t.Fatalf("prior_natives after rollback = %v, want %v", after.GetPriorNatives(), wantPriors)
	}
	// Verify native ownership index restored old native and released rejected handoff native.
	nativeRows := f.rows(natives)
	if string(nativeRows[pastID("gate", wantNative)]) != sid {
		t.Fatalf("old native %q was not re-bound in natives index", wantNative)
	}
	if _, leaked := nativeRows[pastID("gate", "handoff-3")]; leaked {
		t.Fatalf("rejected handoff native remained bound in natives index")
	}
	// Queued follow-up message must remain intact and not have been executed or dropped.
	q := f.queue(sid)
	if len(q) != 1 || q[0].GetText() != "stay-queued" {
		t.Fatalf("queue after rollback = %v, want [stay-queued]", q)
	}
	// Transcript still shows the complete pre-failure history cleanly.
	f.app.transcripts.forget(sid)
	gotTexts := readTranscriptTexts(t, f)
	wantTexts := []string{"u:first", "a:reply:first", "u:second", "a:reply:second"}
	if !slices.Equal(gotTexts, wantTexts) {
		t.Fatalf("transcript after rollback = %v, want %v", gotTexts, wantTexts)
	}
	// Verify ReadLog works cleanly for a peer too.
	if _, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
		t.Fatalf("ReadLog after rollback: %v", err)
	}
}

// While a handoff is pending (between BindHandoff and Applied/RollbackHandoff),
// the previous native id stays reserved in process memory (while durable natives
// already holds only the new native id) so no concurrent session can claim it
// and break rollback, and a hard crash leaves no orphan natives entry. Once
// confirmed by Applied or finished, the reservation is released.
func TestProviderHandoffReservesOldNativeAgainstConcurrentClaim(t *testing.T) {
	f, ha := newHandoffFixture(t)
	cwd := f.session(sid).GetCwd()

	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "initial"})
	s := waitIdleTurns(t, f, 1)
	oldNative := s.GetNative()

	// Seed history so another session can attempt session.create{From: ...}.
	histKey := pastID("gate", oldNative)
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.PastSession{
			Id: histKey, Agent: "gate", Native: oldNative, Cwd: cwd, Title: "old",
		})
		if err != nil {
			return err
		}
		return tx.Put(history, histKey, b)
	}); err != nil {
		t.Fatal(err)
	}

	// Pause between BindHandoff and RollbackHandoff.
	afterBind := make(chan struct{})
	beforeResolve := make(chan struct{})
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.failRollback = true
	ha.afterBind = afterBind
	ha.beforeResolve = beforeResolve
	ha.mu.Unlock()

	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "handoff-will-fail"})
	<-afterBind

	// Concurrent session attempting to claim oldNative during pending handoff
	// must be rejected as bound via the in-memory reservation, while durable
	// natives already holds only the new native id (crash-safe, zero orphans).
	if _, persistedOld := f.rows(natives)[histKey]; persistedOld {
		t.Fatalf("durable natives must not retain old native %q during pending handoff", oldNative)
	}
	f.reject("bound", "session.create", &apppb.CreateSession{
		Id:   "otheraaaaaaaaaaaaaaaaaaaaa",
		From: histKey,
	})

	// Release the turn to roll back: rollback must succeed atomically and keep
	// oldNative bound to sid.
	close(beforeResolve)
	after := waitIdleTurns(t, f, 2)
	if after.GetNative() != oldNative {
		t.Fatalf("native after rollback = %q, want %q", after.GetNative(), oldNative)
	}
	if got := string(f.rows(natives)[histKey]); got != sid {
		t.Fatalf("natives[%s] = %q after rollback, want %q", histKey, got, sid)
	}

	// Returning ErrLostTrack after BindHandoff must release the in-memory
	// reservation so another session can continue oldNative without leaking.
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.lostTrackNext = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "handoff-lost-track"})
	afterLost := waitIdleTurns(t, f, 3)
	if afterLost.GetNative() == oldNative {
		t.Fatalf("lost-track handoff did not keep new native")
	}
	if owner := f.app.handoffOwner("gate", oldNative); owner != "" {
		t.Fatalf("ErrLostTrack leaked handoff reservation for %q: owner=%q", oldNative, owner)
	}
	f.must("session.create", &apppb.CreateSession{
		Id:   "othercccccccccccccccccccca",
		From: histKey,
	})

	// Confirmed handoff also releases its previous native once Applied runs.
	prevBeforeConfirm := afterLost.GetNative()
	histKey2 := pastID("gate", prevBeforeConfirm)
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.PastSession{
			Id: histKey2, Agent: "gate", Native: prevBeforeConfirm, Cwd: cwd, Title: "prev2",
		})
		if err != nil {
			return err
		}
		return tx.Put(history, histKey2, b)
	}); err != nil {
		t.Fatal(err)
	}
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "handoff-succeeds"})
	afterOK := waitIdleTurns(t, f, 4)
	if afterOK.GetNative() == prevBeforeConfirm {
		t.Fatalf("confirmed handoff did not switch native")
	}
	if _, stillBound := f.rows(natives)[histKey2]; stillBound {
		t.Fatalf("old native %q remained locked after confirmed handoff", prevBeforeConfirm)
	}
	f.must("session.create", &apppb.CreateSession{
		Id:   "otherbbbbbbbbbbbbbbbbbbbba",
		From: histKey2,
	})
}

// Simulating a hard process exit (SIGKILL) right after BindHandoff (before
// Applied/RollbackHandoff/recordEnd) leaves no orphan natives entry on disk:
// a fresh App opened over the frozen store lets another session continue the
// previous native cleanly.
func TestProviderHandoffHardRestartLeavesNoOrphanNative(t *testing.T) {
	ha := &handoffAgent{dir: t.TempDir()}
	offered := Offered{ID: "gate", Name: "Gate", Agent: ha}
	store := memStore()
	cwd := t.TempDir()

	app1 := New(offered)
	srv1 := openState(app1, store)
	runCtx, cancelRun := context.WithCancel(t.Context())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		_ = app1.Run(runCtx)
	}()

	if err := srv1.Update(t.Context(), func(tx state.Tx) error {
		return app1.create(tx, &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: cwd})
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv1.Update(t.Context(), func(tx state.Tx) error {
		return app1.sendOwn(tx, keywire.Peer{}, nil, &apppb.SendMessage{SessionId: sid, Text: "initial"})
	}); err != nil {
		t.Fatal(err)
	}
	waitIdle := func(srv *state.State, wantTurns int64) *apppb.Session {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			b, ok, err := srv.Get(t.Context(), sessions, sid)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				s := &apppb.Session{}
				_ = proto.Unmarshal(b.Data, s)
				if s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && s.GetTurns() >= wantTurns {
					return s
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d idle turns", wantTurns)
		return nil
	}
	s1 := waitIdle(srv1, 1)
	oldNative := s1.GetNative()

	// Pause mid-handoff right after BindHandoff (before Applied or rollback).
	afterBind := make(chan struct{})
	beforeResolve := make(chan struct{})
	ha.mu.Lock()
	ha.nextHandoff = true
	ha.afterBind = afterBind
	ha.beforeResolve = beforeResolve
	ha.mu.Unlock()
	if err := srv1.Update(t.Context(), func(tx state.Tx) error {
		return app1.sendOwn(tx, keywire.Peer{}, nil, &apppb.SendMessage{SessionId: sid, Text: "mid-handoff"})
	}); err != nil {
		t.Fatal(err)
	}
	<-afterBind

	// Verify durable store has zero orphan oldNative while app1 still holds
	// its in-memory reservation, then snapshot the store mid-flight (as if
	// SIGKILL terminated app1 before any cleanup ran).
	histKey := pastID("gate", oldNative)
	if owner := app1.handoffOwner("gate", oldNative); owner != sid {
		t.Fatalf("app1 handoffOwner = %q, want %q", owner, sid)
	}
	if _, orphan, err := srv1.Get(t.Context(), natives, histKey); err != nil || orphan {
		t.Fatalf("orphan natives[%s] persisted during pending handoff: orphan=%v err=%v", histKey, orphan, err)
	}
	crashStore := memStore()
	app2 := New(offered)
	srv2 := openState(app2, crashStore)
	defer func() { _ = srv2.Close() }()
	for _, col := range []string{sessions, natives} {
		page, err := srv1.Read(t.Context(), col, 0, 100, 4<<20)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv2.Update(t.Context(), func(tx state.Tx) error {
			for _, r := range page.Rows {
				if r.Deleted {
					continue
				}
				if err := tx.Put(col, r.ID, r.Data); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv2.Update(t.Context(), func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.PastSession{
			Id: histKey, Agent: "gate", Native: oldNative, Cwd: cwd, Title: "old",
		})
		if err != nil {
			return err
		}
		return tx.Put(history, histKey, b)
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv2.Update(t.Context(), func(tx state.Tx) error {
		return app2.create(tx, &apppb.CreateSession{
			Id:   "otherdddddddddddddddddddda",
			From: histKey,
		})
	}); err != nil {
		t.Fatalf("continuing oldNative after hard crash/restart failed: %v", err)
	}

	// Cleanly shut down app1.
	cancelRun()
	close(beforeResolve)
	<-done1
	_ = srv1.Close()
}

func TestCompleteLineSizeNoNewlineAndFullPriorNativesFrameBoundReload(t *testing.T) {
	// completeLineSize returns 0 for a file with no newline.
	noNL := filepath.Join(t.TempDir(), "no-newline.jsonl")
	if err := os.WriteFile(noNL, bytes.Repeat([]byte("a"), 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := completeLineSize(noNL); got != 0 {
		t.Fatalf("completeLineSize(no-newline) = %d, want 0", got)
	}

	// Verify exact 64 MiB (maxLine) reverse-scan cutoff boundary using a sparse file:
	// newline at offset 0 of a (maxLine+1)-byte file is just outside the tail window
	// -> returns 0; newline at offset 1 (at floor == 1) is inside -> returns 2.
	sparsePath := filepath.Join(t.TempDir(), "sparse-64m.jsonl")
	sf, err := os.Create(sparsePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sf.WriteAt([]byte{'\n'}, 0); err != nil {
		_ = sf.Close()
		t.Fatal(err)
	}
	if _, err := sf.WriteAt([]byte{'x'}, maxLine); err != nil {
		_ = sf.Close()
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}
	if got := completeLineSize(sparsePath); got != 0 {
		t.Fatalf("completeLineSize(newline beyond 64MiB tail) = %d, want 0", got)
	}
	sf, err = os.OpenFile(sparsePath, os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sf.WriteAt([]byte{'\n'}, 1); err != nil {
		_ = sf.Close()
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}
	if got := completeLineSize(sparsePath); got != 2 {
		t.Fatalf("completeLineSize(newline at 64MiB floor) = %d, want 2", got)
	}

	// Build a full-cap (16 x 256B) prior_natives session, verify it stays well
	// within state.FrameBound(state.DefaultLimits(), nil), syncs over a real
	// uncompressed keywire + state.Client transport, and reloads after restart.
	ha := &handoffAgent{dir: t.TempDir()}
	offered := Offered{ID: "gate", Name: "Gate", Agent: ha}
	store := memStore()
	app1 := New(offered)
	srv1 := openState(app1, store)
	ctx := t.Context()

	var priors []*apppb.PriorNative
	var wantTexts []string
	for i := range maxCopied {
		nat := fmt.Sprintf("%02d-%s", i, strings.Repeat("p", maxNative-3))
		line := fmt.Sprintf("user\tp-%02d\tseg-%02d\n", i, i)
		if err := ha.appendLine(nat, line); err != nil {
			t.Fatal(err)
		}
		priors = append(priors, &apppb.PriorNative{Native: nat, Size: int64(len(line))})
		wantTexts = append(wantTexts, fmt.Sprintf("u:seg-%02d", i))
	}
	curNat := "cur-" + strings.Repeat("c", maxNative-4)
	curLine := "user\tp-cur\tseg-cur\n"
	if err := ha.appendLine(curNat, curLine); err != nil {
		t.Fatal(err)
	}
	wantTexts = append(wantTexts, "u:seg-cur")

	sess := &apppb.Session{
		Id:           sid,
		Agent:        "gate",
		Cwd:          t.TempDir(),
		Native:       curNat,
		PriorNatives: priors,
		State:        apppb.SessionState_SESSION_STATE_IDLE,
	}
	raw, err := proto.Marshal(sess)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := state.FrameBound(state.DefaultLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= bound {
		t.Fatalf("full 16x256B prior_natives Session (%d bytes) exceeds frame bound %d", len(raw), bound)
	}
	if err := srv1.Update(ctx, func(tx state.Tx) error {
		return saveSession(tx, sess)
	}); err != nil {
		t.Fatal(err)
	}

	// Verify real uncompressed State/Client wire transport stays within FrameBound.
	p := newNodePair(t)
	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv1.Extension()}, DisableCompression: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "phone", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(ctx, state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devState.Close() })
	dev, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()}, DisableCompression: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	syncCtx, cancelSync := context.WithTimeout(ctx, 5*time.Second)
	defer cancelSync()
	cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(p.k1.Public) {
		if syncCtx.Err() != nil {
			t.Fatal("device did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	sub, err := cl.Subscribe(syncCtx, sessions, nil)
	if err != nil {
		t.Fatalf("Subscribe sessions over real State/Client: %v", err)
	}
	var syncedSess *apppb.Session
	for b := (state.Batch{}); !b.Synced; {
		if b, err = sub.Next(syncCtx); err != nil {
			t.Fatalf("receiving full 16x256B prior_natives over real transport failed: %v", err)
		}
		for _, r := range b.Rows {
			if r.ID == sid {
				got := &apppb.Session{}
				if err := proto.Unmarshal(r.Data, got); err != nil {
					t.Fatal(err)
				}
				syncedSess = got
			}
		}
	}
	_ = sub.Close()
	if syncedSess == nil || len(syncedSess.GetPriorNatives()) != maxCopied {
		t.Fatalf("synced session prior_natives = %v, want %d", syncedSess, maxCopied)
	}

	_ = node.Close()
	hs.Close()
	_ = srv1.Close()

	// Fresh App + State over the same store simulates full Node restart.
	app2 := New(offered)
	srv2 := openState(app2, store)
	defer func() { _ = srv2.Close() }()

	page, err := app2.transcripts.readLog(ctx, transcript(sid), 0, 1000, 4<<20)
	if err != nil {
		t.Fatalf("readLog after restart: %v", err)
	}
	var gotTexts []string
	for _, b := range page.Entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(b, it); err != nil {
			t.Fatal(err)
		}
		if u := it.GetUser(); u != nil {
			gotTexts = append(gotTexts, "u:"+u.GetText())
		}
	}
	if !slices.Equal(gotTexts, wantTexts) {
		t.Fatalf("reloaded 16-prior transcript = %v, want %v", gotTexts, wantTexts)
	}
}
