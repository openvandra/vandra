package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	followSessionQuery = "session.follow"
	// maxFollowWait bounds how long a follow waits for news.
	maxFollowWait = time.Minute
	// maxFollowWaiters bounds the follows waiting at once on this Node.
	maxFollowWaiters = 1024
	// followQueryReserve leaves room for a ForwardedAnswer envelope around
	// SessionFollowed so forwarded token follows also fit within MaxQueryResult.
	followQueryReserve = 128
)

// followWaits wakes the follows waiting on a session when its transcript
// or live log changes, and bounds the follows waiting, those waiting for a
// turn to end included.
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

// hold takes a waiting follow's place for one that wakes on nothing
// here, and what gives it back; false when too many follows wait already.
func (w *followWaits) hold() (func(), bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n >= maxFollowWaiters {
		return nil, false
	}
	w.n++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.n--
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

// followSession waits outside any write transaction.
func (a *App) followSession(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	_, token := tokenFrom(ctx, peer)
	var req apppb.FollowSession
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed follow")
	}
	if !validID(req.GetId()) {
		return nil, invalid("invalid session id")
	}
	from := followPlace{}
	if c := req.GetCursor(); c != "" {
		var ok bool
		if from, ok = parseFollowCursor(c); !ok {
			return nil, invalid("cursor is not one from follow")
		}
	}
	untilIdle := req.GetUntil() == "idle"
	if req.GetUntil() != "" && !untilIdle {
		return nil, invalid(`until is "idle" or empty`)
	}
	wait := min(time.Duration(req.GetWait())*time.Second, maxFollowWait)
	if untilIdle && wait == 0 {
		wait = maxFollowWait
	}
	deadline := time.Now().Add(wait)
	for {
		out, done, err := a.followOnce(ctx, req.GetId(), from, deadline, untilIdle, token)
		if err != nil || done {
			if err != nil {
				return nil, err
			}
			return proto.Marshal(out)
		}
	}
}

// followOnce answers req if there is news, or with untilIdle once no turn
// runs, or when its wait is over; and waits for a change otherwise, done
// false then. A turn starting or ending is news.
func (a *App) followOnce(ctx context.Context, id string, from followPlace, deadline time.Time, untilIdle, token bool) (*apppb.SessionFollowed, bool, error) {
	// Watched before reading, so that no change between the two is
	// missed. A follow until idle wakes only as a turn starts or ends:
	// reading again at every word a turn writes would be for nothing.
	var changed <-chan struct{}
	if time.Until(deadline) > 0 {
		var stop func()
		var ok bool
		if untilIdle {
			stop, ok = a.followWaits.hold()
		} else {
			changed, stop, ok = a.followWaits.watch(id)
		}
		if !ok {
			return nil, false, busyFollowing()
		}
		defer stop()
	}
	out, at, events, err := a.followed(ctx, id, from, untilIdle, token)
	if err != nil {
		return nil, false, err
	}
	news := len(out.GetTurns()) > 0 || out.GetStartedOver() || !bytes.Equal(at.liveEpoch, from.liveEpoch) || at.liveHead != from.liveHead
	if untilIdle {
		// Past what one answer holds, the caller reads the rest first.
		news = !out.GetRunning() || out.GetMore()
	}
	if news || time.Until(deadline) <= 0 {
		return out, true, nil
	}
	waiting, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	turned := a.turnChanges(waiting, id, events, !untilIdle)
	select {
	case <-changed:
		return nil, false, nil
	case <-turned:
		if untilIdle {
			return nil, false, nil
		}
		// That a turn started or ended is news, with what it wrote.
		out, _, _, err := a.followed(ctx, id, from, false, token)
		return out, err == nil, err
	case <-waiting.Done():
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		// Read again, past the deadline, so as not to wait: what the
		// session wrote during the wait is in the answer.
		return nil, false, nil
	}
}

// turnChanges is closed once a turn of session id starts or ends after
// at, the events feed's head, until ctx ends. When wakeOnRequest is true,
// an opened request for session id also wakes the wait.
func (a *App) turnChanges(ctx context.Context, id string, at state.FeedCursor, wakeOnRequest bool) <-chan struct{} {
	ch := make(chan struct{})
	sub, err := a.srv.SubscribeFeed(ctx, eventsFeed, &at)
	if err != nil {
		// The wait still ends with news of the transcript, or in time.
		return ch
	}
	go func() {
		defer func() { _ = sub.Close() }()
		for {
			b, err := sub.Next(ctx)
			if err != nil {
				return
			}
			if turnEventIn(b, id, wakeOnRequest) {
				close(ch)
				return
			}
		}
	}()
	return ch
}

// turnEventIn says whether b may hold a turn of session id starting or
// ending (or opening a request when wakeOnRequest is true), or a reset
// or loss that leaves it unknown.
func turnEventIn(b state.FeedBatch, id string, wakeOnRequest bool) bool {
	if b.Reset || b.Missed > 0 {
		return true
	}
	for _, entry := range b.Entries {
		e, err := eventOf(entry)
		if err != nil {
			return true
		}
		if e.GetSession() != id {
			continue
		}
		if slices.Contains(e.GetSessionStatus().GetChanged(), "running") {
			return true
		}
		if wakeOnRequest && e.GetRequestOpened() != nil {
			return true
		}
	}
	return false
}

// followed is what session id did past from, now, and where that leaves
// off; and the events feed's head as it read whether a turn runs. Without
// a cursor it starts now or, for a follow until idle, where the latest
// turn began.
func (a *App) followed(ctx context.Context, id string, from followPlace, untilIdle, token bool) (*apppb.SessionFollowed, followPlace, state.FeedCursor, error) {
	out := &apppb.SessionFollowed{Turns: []*apppb.ReadTurn{}, Live: []*apppb.ReadTurn{}}
	var events state.FeedCursor
	var began *turnStart
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		out.Running = s.GetState() != apppb.SessionState_SESSION_STATE_IDLE
		if untilIdle && len(from.epoch) == 0 {
			if began, err = latestTurnStart(tx, s); err != nil {
				return err
			}
		}
		if events, err = tx.FeedHead(eventsFeed); err != nil {
			return err
		}
		out.Session, err = a.party(tx, id)
		return err
	}); err != nil {
		return nil, followPlace{}, events, err
	}
	log := transcript(id)
	head, err := a.transcripts.readLog(ctx, log, math.MaxUint64, 0, 0)
	if err != nil {
		return nil, followPlace{}, events, err
	}
	after := from.after
	switch {
	case len(from.epoch) == 0 && untilIdle:
		after = head.Start
		if began != nil && bytes.Equal(began.epoch, head.Epoch[:]) && began.at >= head.Start && began.at <= head.Head {
			after = began.at
		}
	case len(from.epoch) == 0:
		after = head.Head
	case !bytes.Equal(from.epoch, head.Epoch[:]) || after > head.Head || after < head.Start:
		after, out.StartedOver = head.Start, true
	}
	size := 0
	calls := uiCalls{}
	pageStart := after
	for after < head.Head && len(out.Turns) < maxReadLimit && size < maxReadBytes {
		page, err := a.transcripts.readLog(ctx, log, after, maxReadLimit-len(out.Turns), 256<<10)
		if err != nil {
			return nil, followPlace{}, events, err
		}
		if page.Epoch != head.Epoch || len(page.Entries) == 0 {
			break
		}
		for _, b := range page.Entries {
			var it apppb.Item
			if err := proto.Unmarshal(b, &it); err != nil {
				return nil, followPlace{}, events, err
			}
			after++
			if token {
				hideLink(&it)
			}
			a.priorUICalls(ctx, log, head.Epoch, head.Start, pageStart, calls, &it)
			if turn, ok := calls.render(&it); ok {
				out.Turns = append(out.Turns, turn)
				size += len(turn.GetText())
			}
			if len(out.Turns) == maxReadLimit || size >= maxReadBytes {
				break
			}
		}
	}
	out.More = after < head.Head
	items, epoch, liveHead, full := a.liveLogs.place(id)
	out.LiveFull = full
	at := followPlace{epoch: head.Epoch[:], after: after, liveEpoch: epoch[:], liveHead: liveHead}
	out.Cursor = at.cursor()
	budget := state.DefaultLimits().MaxQueryResult - followQueryReserve
	used := proto.Size(out)
	for _, it := range items {
		if token {
			hideLink(it)
		}
		a.priorUICalls(ctx, log, head.Epoch, head.Start, head.Head, calls, it)
		turn, ok := calls.render(it)
		if !ok {
			continue
		}
		itemSize := proto.Size(&apppb.SessionFollowed{Live: []*apppb.ReadTurn{turn}})
		// Reserve 2 bytes in case setting LiveFull=true grows the encoded response.
		if used+itemSize > budget-2 {
			out.LiveFull = true
			break
		}
		out.Live = append(out.Live, turn)
		used += itemSize
	}
	for len(out.Live) > 0 && proto.Size(out) > budget {
		out.Live = out.Live[:len(out.Live)-1]
		out.LiveFull = true
	}
	return out, at, events, nil
}

// turnStart is where in the transcript a turn began.
type turnStart struct {
	epoch []byte
	at    uint64
}

// latestTurnStart is where s's latest turn began: the one running, or the
// last ended; or, while a turn is asked of s but not yet begun, where the
// one before it ended. Nil before any turn this Node ran.
func latestTurnStart(tx state.Tx, s *apppb.Session) (*turnStart, error) {
	running := s.GetState() != apppb.SessionState_SESSION_STATE_IDLE
	// A turn is counted as it is taken from the queue, and recorded once
	// it begins: until then, the one before it is the latest recorded.
	for n := s.GetTurns(); n > 0 && n+1 >= s.GetTurns(); n-- {
		r, ok, err := loadTurn(tx, s.GetId(), turnID(n))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if r.End != nil && (running || n < s.GetTurns()) {
			return &turnStart{r.GetEpoch(), r.GetEnd()}, nil
		}
		return &turnStart{r.GetEpoch(), r.GetStart()}, nil
	}
	return nil, nil
}

// followPlace is where a follow left off: the transcript's epoch and
// offset, then the live log's.
type followPlace struct {
	epoch     []byte
	after     uint64
	liveEpoch []byte
	liveHead  uint64
}

func (p followPlace) cursor() string {
	enc := base64.RawURLEncoding.EncodeToString
	return strings.Join([]string{enc(p.epoch), strconv.FormatUint(p.after, 10), enc(p.liveEpoch), strconv.FormatUint(p.liveHead, 10)}, ".")
}

func parseFollowCursor(c string) (followPlace, bool) {
	parts := strings.Split(c, ".")
	if len(parts) != 4 {
		return followPlace{}, false
	}
	epoch, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	after, err2 := strconv.ParseUint(parts[1], 10, 64)
	liveEpoch, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	liveHead, err4 := strconv.ParseUint(parts[3], 10, 64)
	if err := errors.Join(err1, err2, err3, err4); err != nil || len(epoch) == 0 || len(epoch) > 32 || len(liveEpoch) > 32 {
		return followPlace{}, false
	}
	return followPlace{epoch, after, liveEpoch, liveHead}, true
}
