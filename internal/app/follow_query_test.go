package app

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func noFollowOutcome(t *testing.T, store *state.MemStore, peer keywire.Key, id [16]byte) {
	t.Helper()
	if out, ok, err := store.Outcome(t.Context(), state.CommandKey{Peer: peer, ID: id}); err != nil || ok {
		t.Fatalf("unexpected outcome for %s: %v", out.Name, err)
	}
}

func TestFollowTokenQueriesLeaveNoOutcomes(t *testing.T) {
	one, two, _, twoNodes := newNodeFixtures(t)
	token, kept := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	for _, target := range []*fixture{one, two} {
		cursor := ""
		for _, wait := range []string{"0", "1"} {
			key := wait + target.app.sessionURI(sidA)
			req := httptest.NewRequest("POST", "/", nil)
			req.Header.Set("Idempotency-Key", key)
			id := commandID(req, kept)
			code, out := one.api(loopback, token, followSessionQuery, `{"session":"`+target.app.sessionURI(sidA)+`","cursor":"`+cursor+`","wait":`+wait+`}`, "Idempotency-Key", key)
			if code != 200 || out["cursor"] == nil {
				t.Fatalf("follow: %d %v", code, out)
			}
			cursor = out["cursor"].(string)
			noFollowOutcome(t, target.store, tokenPeerKey(kept.GetId()), id)
			noFollowOutcome(t, target.store, twoNodes.key, id)
		}
	}
}

func TestFollowSlotsReleaseOnCancellation(t *testing.T) {
	// As on the largest host: its burst of follows must pass authorization
	// as well as the pools.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(64))
	f, _ := newMessagingFixture(t)
	_, tok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	peer := keywire.Peer{Key: tokenPeerKey(tok.GetId())}
	ctx := withToken(f.ctx, tok)
	first, _, _, err := f.app.followed(ctx, sidA, followPlace{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := proto.Marshal(&apppb.FollowSession{Id: sidA, Cursor: first.GetCursor(), Wait: 60})
	follow := func(ctx context.Context) error {
		_, err := f.srv.Call(ctx, peer, state.KindQuery, [16]byte{}, followSessionQuery, args)
		return err
	}
	slots := followSlots()
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, slots)
	for range slots {
		go func() { done <- follow(waiting) }()
	}
	f.eventually("all follow slots occupied", func() bool {
		select {
		case err := <-done:
			t.Fatalf("follow ended before cancellation: %v", err)
		default:
		}
		f.app.followWaits.mu.Lock()
		defer f.app.followWaits.mu.Unlock()
		return f.app.followWaits.n == slots
	})
	// Past its slots a follow waits its turn; only one that waits longer
	// than queryWait is told busy.
	defer func(d time.Duration) { queryWait = d }(queryWait)
	queryWait = 200 * time.Millisecond
	var failure *state.Failure
	start := time.Now()
	if err := follow(ctx); !errors.As(err, &failure) || failure.Code != "busy" || time.Since(start) < queryWait {
		t.Fatalf("overload: %v after %s", err, time.Since(start))
	}
	queryWait = time.Minute
	now, _ := proto.Marshal(&apppb.FollowSession{Id: sidA})
	queued := make(chan error, 1)
	go func() {
		_, err := f.srv.Call(ctx, peer, state.KindQuery, [16]byte{}, followSessionQuery, now)
		queued <- err
	}()
	read, _ := proto.Marshal(&apppb.ReadSession{Id: sidA})
	if _, err := f.srv.Call(ctx, peer, state.KindQuery, [16]byte{}, readSessionQuery, read); err != nil {
		t.Fatalf("ordinary query: %v", err)
	}
	select {
	case err := <-queued:
		t.Fatalf("a follow past the slots went ahead: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	if err := <-queued; err != nil {
		t.Fatalf("queued follow: %v", err)
	}
	for range slots {
		select {
		case err := <-done:
			// Keywire reports a canceled query as a timeout.
			if !errors.As(err, &failure) || failure.Code != "timeout" {
				t.Fatalf("canceled follow: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("follow did not stop")
		}
	}
	args, _ = proto.Marshal(&apppb.FollowSession{Id: sidA})
	if err := follow(ctx); err != nil {
		t.Fatalf("after cancellation: %v", err)
	}
}

func TestOldFollowCommandRequiresUpgradeBeforeRecording(t *testing.T) {
	one, two, n, back := newNodeFixtures(t)
	cl, err := n.Client(one.ctx, n.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := [16]byte{1}
	args, _ := proto.Marshal(&apppb.FollowSession{Id: sidA})
	_, err = cl.CommandResult(one.ctx, id, followSessionQuery, args)
	requireFollowUpgrade(t, err)
	noFollowOutcome(t, two.store, back.key, id)
}

func requireFollowUpgrade(t *testing.T, err error) {
	t.Helper()
	var f *state.Failure
	if !errors.As(err, &f) || f.Code != "upgrade_required" || !strings.Contains(strings.ToLower(f.Message), "upgrade") {
		t.Fatalf("expected upgrade error, got %v", err)
	}
}

func TestFollowQueriesRequireUpgradeOnCommandOnlyNode(t *testing.T) {
	p := newNodePair(t)
	n, back := p.nodes()
	open := func() *state.State {
		s, err := state.Open(t.Context(), state.Options{Store: memStore()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	client, old := open(), open()
	for _, name := range []string{followSessionQuery, tokenForwardCommand} {
		if err := old.HandleUnlocked(name, func(context.Context, state.UnlockedCall) error {
			t.Error("query fell back to a command")
			return nil
		}, state.Nodes); err != nil {
			t.Fatal(err)
		}
	}
	p.wire(n, back, client, old)
	cl, err := n.Client(t.Context(), n.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{followSessionQuery, tokenFollowQuery} {
		_, err = remoteFollow(t.Context(), cl, name, nil)
		requireFollowUpgrade(t, err)
	}
}

func TestTokenFollowRejectsOtherMethods(t *testing.T) {
	one, two, n, _ := newNodeFixtures(t)
	_, tok := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	cl, err := n.Client(one.ctx, n.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ route, method, code string }{
		{tokenFollowQuery, readSessionQuery, "invalid"},
		{tokenFollowQuery, "session.send", "invalid"},
		{tokenForwardQuery, followSessionQuery, "upgrade_required"},
	} {
		b, _ := proto.Marshal(&apppb.ForwardTokenCall{Token: tok.GetId(), CommandId: make([]byte, 16), Method: tc.method})
		_, err := cl.Query(one.ctx, tc.route, b)
		var f *state.Failure
		if !errors.As(err, &f) || f.Code != tc.code {
			t.Fatalf("%s on %s: %v", tc.method, tc.route, err)
		}
	}
}

// Opening the hotfix over a store from the old Node must preserve both
// write replay and the epoch under which clients first submitted it.
func TestFollowUpgradeKeepsWriteReplay(t *testing.T) {
	store := memStore()
	ctx := t.Context()
	peer := keywire.Peer{Key: keywire.Key{1}}
	id := [16]byte{9}
	calls := 0
	send := func(limits state.Limits) state.OutcomeMeta {
		t.Helper()
		s, err := state.Open(ctx, state.Options{Store: store, Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Handle("session.send", func(context.Context, state.Call) error { calls++; return nil }, state.Local); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Call(ctx, peer, state.KindCommand, id, "session.send", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var meta state.OutcomeMeta
		if err := store.Update(ctx, func(tx state.StoreTx) error {
			m, ok, err := tx.OutcomeMeta()
			if !ok {
				return errors.New("missing outcome metadata")
			}
			meta = m
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return meta
	}
	before := send(state.DefaultLimits())
	after := send(Limits())
	if calls != 1 || before.Epoch != after.Epoch || after.AgeMs != before.AgeMs {
		t.Fatalf("write calls %d, epoch changed %t, age %d to %d", calls, before.Epoch != after.Epoch, before.AgeMs, after.AgeMs)
	}
}

// Past its slots and the calls that may wait for them, a query is told
// busy at once; one waiting that its caller gives up on frees its place.
func TestQueryAdmissionBoundsTheCallsWaiting(t *testing.T) {
	defer func(d time.Duration) { queryWait = d }(queryWait)
	queryWait = time.Minute
	pool := newQueryPool(1, "full")
	admit := pool.admit
	release, err := admit(t.Context(), keywire.Peer{}, "q", 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, queuedPerSlot)
	for range queuedPerSlot {
		go func() {
			rel, err := admit(waiting, keywire.Peer{}, "q", 0)
			if rel != nil {
				rel()
			}
			done <- err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(pool.queued) < queuedPerSlot {
		if time.Now().After(deadline) {
			t.Fatalf("%d calls waiting, want %d", len(pool.queued), queuedPerSlot)
		}
		time.Sleep(time.Millisecond)
	}
	var rej *state.Rejection
	start := time.Now()
	if _, err := admit(t.Context(), keywire.Peer{}, "q", 0); !errors.As(err, &rej) || rej.Code != "busy" || time.Since(start) > time.Second {
		t.Fatalf("a call past those waiting: %v after %s", err, time.Since(start))
	}
	cancel()
	for range queuedPerSlot {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("a waiting call given up on: %v", err)
		}
	}
	release()
	rel, err := admit(t.Context(), keywire.Peer{}, "q", 0)
	if err != nil {
		t.Fatalf("after the waiting gave up: %v", err)
	}
	rel()
}

func TestFollowBoundsCombinedPersistedAndLiveMultibyteReasoning(t *testing.T) {
	f, _ := newMessagingFixture(t)
	_, tok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	peer := keywire.Peer{Key: tokenPeerKey(tok.GetId())}
	ctx := withToken(f.ctx, tok)

	// Record initial cursor before persisted turns so follow returns both
	// persisted transcript turns (>16 KiB) and live reasoning items together.
	initial, _, _, err := f.app.followed(ctx, sidA, followPlace{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		f.send(sidA, strings.Repeat("😀", 1500))
		f.waitIdle(sidA)
	}
	liveTurn := &turn{}
	longReasoning := strings.Repeat("😀", maxReadChars)
	for i := range maxLiveItems {
		item := &apppb.Item{
			Id:   fmt.Sprintf("reasoning-%02d", i),
			Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: longReasoning}},
		}
		if !f.app.liveLogs.put(sidA, liveTurn, item, "") {
			t.Fatalf("live log refused item %d before reaching %d", i, maxLiveItems)
		}
	}
	args, _ := proto.Marshal(&apppb.FollowSession{Id: sidA, Cursor: initial.GetCursor()})
	raw, err := f.srv.Call(ctx, peer, state.KindQuery, [16]byte{}, followSessionQuery, args)
	if err != nil {
		t.Fatalf("session.follow exceeded query limit: %v", err)
	}
	limit := state.DefaultLimits().MaxQueryResult
	if len(raw) > limit {
		t.Fatalf("encoded SessionFollowed %d exceeds MaxQueryResult %d", len(raw), limit)
	}
	if wrapped := proto.Size(&apppb.ForwardedAnswer{Answer: raw}); wrapped > limit {
		t.Fatalf("wrapped ForwardedAnswer %d exceeds MaxQueryResult %d", wrapped, limit)
	}
	var out apppb.SessionFollowed
	if err := proto.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal SessionFollowed: %v", err)
	}
	if len(out.GetTurns()) != 6 {
		t.Fatalf("persisted turns = %d, want 6", len(out.GetTurns()))
	}
	if out.GetCursor() == "" || out.GetCursor() == initial.GetCursor() {
		t.Fatalf("cursor not advanced: initial=%q got=%q", initial.GetCursor(), out.GetCursor())
	}
	if !out.GetLiveFull() {
		t.Fatalf("expected LiveFull=true when live reasoning is trimmed to fit MaxQueryResult")
	}
	if len(out.GetLive()) == 0 || len(out.GetLive()) >= maxLiveItems {
		t.Fatalf("live count = %d, want partial subset of %d", len(out.GetLive()), maxLiveItems)
	}
}
