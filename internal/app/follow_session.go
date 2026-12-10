package app

import (
	"bytes"
	"context"
	"math"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	followSessionCommand = "session.follow"
	// maxFollowWait bounds how long a follow waits for news.
	maxFollowWait = time.Minute
	// maxFollowWaiters bounds the follows waiting at once on this Node.
	maxFollowWaiters = 64
)

// followWaits wakes the follows waiting on a session when its transcript
// or live log changes.
type followWaits struct {
	mu    sync.Mutex
	waits map[string]map[chan struct{}]struct{}
	n     int
}

// watch returns a channel closed at the session's next change, and what
// stops watching; false when too many follows wait already.
func (w *followWaits) watch(session string) (<-chan struct{}, func(), bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n >= maxFollowWaiters {
		return nil, nil, false
	}
	if w.waits == nil {
		w.waits = map[string]map[chan struct{}]struct{}{}
	}
	if w.waits[session] == nil {
		w.waits[session] = map[chan struct{}]struct{}{}
	}
	ch := make(chan struct{})
	w.waits[session][ch] = struct{}{}
	w.n++
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if _, ok := w.waits[session][ch]; ok {
			delete(w.waits[session], ch)
			if len(w.waits[session]) == 0 {
				delete(w.waits, session)
			}
			w.n--
		}
	}, true
}

// changed wakes the follows waiting on session.
func (w *followWaits) changed(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for ch := range w.waits[session] {
		close(ch)
		w.n--
	}
	delete(w.waits, session)
}

func busyFollowing() error {
	return &state.Rejection{Code: "busy", Message: "this Node has too many follows waiting; follow again without waiting, or later"}
}

// followSession answers session.follow. It runs unlocked: a follow that
// waits holds nothing of the state's.
func (a *App) followSession(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var req apppb.FollowSession
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed follow")
	}
	if !validID(req.GetId()) {
		return nil, invalid("invalid session id")
	}
	wait := min(time.Duration(req.GetWaitMs())*time.Millisecond, maxFollowWait)
	deadline := time.Now().Add(wait)
	for {
		out, done, err := a.followOnce(ctx, &req, deadline)
		if err != nil || done {
			if err != nil {
				return nil, err
			}
			return proto.Marshal(out)
		}
	}
}

// followOnce answers req if there is news or its wait is over, and waits
// for a change otherwise, done false then.
func (a *App) followOnce(ctx context.Context, req *apppb.FollowSession, deadline time.Time) (*apppb.SessionFollowed, bool, error) {
	// Watched before reading, so that no change between the two is
	// missed.
	var changed <-chan struct{}
	if time.Until(deadline) > 0 {
		ch, stop, ok := a.followWaits.watch(req.GetId())
		if !ok {
			return nil, false, busyFollowing()
		}
		defer stop()
		changed = ch
	}
	out, err := a.followed(ctx, req)
	if err != nil {
		return nil, false, err
	}
	news := len(out.GetTurns()) > 0 || out.GetStartedOver() || !bytes.Equal(out.GetLiveEpoch(), req.GetLiveEpoch()) || out.GetLiveHead() != req.GetLiveHead()
	left := time.Until(deadline)
	if news || left <= 0 {
		return out, true, nil
	}
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case <-changed:
		return nil, false, nil
	case <-timer.C:
		return out, true, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// followed is what session req.Id did past req's cursor, now.
func (a *App) followed(ctx context.Context, req *apppb.FollowSession) (*apppb.SessionFollowed, error) {
	id := req.GetId()
	out := &apppb.SessionFollowed{Turns: []*apppb.ReadTurn{}, Live: []*apppb.ReadTurn{}}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		out.Running = s.GetState() != apppb.SessionState_SESSION_STATE_IDLE
		out.Session, err = a.party(tx, id)
		return err
	}); err != nil {
		return nil, err
	}
	log := transcript(id)
	head, err := a.transcripts.readLog(ctx, log, math.MaxUint64, 0, 0)
	if err != nil {
		return nil, err
	}
	after := req.GetAfter()
	switch {
	case len(req.GetEpoch()) == 0:
		after = head.Head
	case !bytes.Equal(req.GetEpoch(), head.Epoch[:]) || after > head.Head || after < head.Start:
		after, out.StartedOver = head.Start, true
	}
	size := 0
	for after < head.Head && len(out.Turns) < maxReadLimit && size < maxReadBytes {
		page, err := a.transcripts.readLog(ctx, log, after, maxReadLimit-len(out.Turns), 256<<10)
		if err != nil {
			return nil, err
		}
		if page.Epoch != head.Epoch || len(page.Entries) == 0 {
			break
		}
		for _, b := range page.Entries {
			var it apppb.Item
			if err := proto.Unmarshal(b, &it); err != nil {
				return nil, err
			}
			after++
			if turn, ok := readTurn(&it); ok {
				out.Turns = append(out.Turns, turn)
				size += len(turn.GetText())
			}
			if len(out.Turns) == maxReadLimit || size >= maxReadBytes {
				break
			}
		}
	}
	out.Epoch, out.After, out.More = head.Epoch[:], after, after < head.Head
	items, epoch, liveHead, full := a.liveLogs.place(id)
	out.LiveEpoch, out.LiveHead, out.LiveFull = epoch[:], liveHead, full
	for _, it := range items {
		if turn, ok := readTurn(it); ok {
			out.Live = append(out.Live, turn)
		}
	}
	return out, nil
}
