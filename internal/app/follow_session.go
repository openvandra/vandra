package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strconv"
	"strings"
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
	from := followPlace{}
	if c := req.GetCursor(); c != "" {
		var ok bool
		if from, ok = parseFollowCursor(c); !ok {
			return nil, invalid("cursor is not one from follow")
		}
	}
	wait := min(time.Duration(req.GetWait())*time.Second, maxFollowWait)
	deadline := time.Now().Add(wait)
	for {
		out, done, err := a.followOnce(ctx, req.GetId(), from, deadline)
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
func (a *App) followOnce(ctx context.Context, id string, from followPlace, deadline time.Time) (*apppb.SessionFollowed, bool, error) {
	// Watched before reading, so that no change between the two is
	// missed.
	var changed <-chan struct{}
	if time.Until(deadline) > 0 {
		ch, stop, ok := a.followWaits.watch(id)
		if !ok {
			return nil, false, busyFollowing()
		}
		defer stop()
		changed = ch
	}
	out, at, err := a.followed(ctx, id, from)
	if err != nil {
		return nil, false, err
	}
	news := len(out.GetTurns()) > 0 || out.GetStartedOver() || !bytes.Equal(at.liveEpoch, from.liveEpoch) || at.liveHead != from.liveHead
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

// followed is what session id did past from, now, and where that leaves
// off.
func (a *App) followed(ctx context.Context, id string, from followPlace) (*apppb.SessionFollowed, followPlace, error) {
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
		return nil, followPlace{}, err
	}
	log := transcript(id)
	head, err := a.transcripts.readLog(ctx, log, math.MaxUint64, 0, 0)
	if err != nil {
		return nil, followPlace{}, err
	}
	after := from.after
	switch {
	case len(from.epoch) == 0:
		after = head.Head
	case !bytes.Equal(from.epoch, head.Epoch[:]) || after > head.Head || after < head.Start:
		after, out.StartedOver = head.Start, true
	}
	size := 0
	for after < head.Head && len(out.Turns) < maxReadLimit && size < maxReadBytes {
		page, err := a.transcripts.readLog(ctx, log, after, maxReadLimit-len(out.Turns), 256<<10)
		if err != nil {
			return nil, followPlace{}, err
		}
		if page.Epoch != head.Epoch || len(page.Entries) == 0 {
			break
		}
		for _, b := range page.Entries {
			var it apppb.Item
			if err := proto.Unmarshal(b, &it); err != nil {
				return nil, followPlace{}, err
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
	out.More = after < head.Head
	items, epoch, liveHead, full := a.liveLogs.place(id)
	out.LiveFull = full
	at := followPlace{epoch: head.Epoch[:], after: after, liveEpoch: epoch[:], liveHead: liveHead}
	out.Cursor = at.cursor()
	for _, it := range items {
		if turn, ok := readTurn(it); ok {
			out.Live = append(out.Live, turn)
		}
	}
	return out, at, nil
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
