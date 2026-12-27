package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ErrDetached is the cause the Node's context ends with when it stops for
// a while, as to restart or upgrade, rather than for good: agents that can
// carry on do, and the next Node follows their turns again.
var ErrDetached = errors.New("app: the Node is restarting")

// ErrLostTrack says the Node lost touch with an agent that may still be
// running the turn: it is followed again, as after a restart.
var ErrLostTrack = errors.New("app: lost track of the agent")

const (
	// maxRetracks bounds following a turn again after losing track of it.
	maxRetracks = 5
	// retrackAfter is how long the Node waits to follow it again.
	retrackAfter = 250 * time.Millisecond
)

// retrack says whether session id's turn, whose agent the Node lost track
// of, is to be followed again, and has it followed after a while.
func (a *App) retrack(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retracks[id] >= maxRetracks {
		return false
	}
	a.retracks[id]++
	delete(a.active, id)
	time.AfterFunc(retrackAfter, func() { a.touch(id) })
	return true
}

// ErrNoTurn says an agent is not running the turn asked after.
var ErrNoTurn = errors.New("app: the agent is not running that turn")

// Reattacher is an Agent whose turns outlive the Node. Its Turn, when ctx
// ends with ErrDetached as the cause, returns at once and leaves the turn
// running.
type Reattacher interface {
	// Reattach follows the turn s was running when the last Node stopped,
	// as Turn would have, and returns when it ends; ErrNoTurn if the
	// agent is not running it. What the turn did meanwhile is told to out
	// again.
	Reattach(ctx context.Context, s SessionRef, out Output) error
}

// sessionPage bounds the sessions read at once on starting.
const sessionPage = 256

// indexSessions rebuilds the admission indexes before clients can submit work.
func (a *App) indexSessions(ctx context.Context) error {
	_, imported, err := a.srv.Get(ctx, edgeState, "imported")
	if err != nil {
		return err
	}
	rows := make(map[string]*parentRow)
	var after uint64
	for {
		page, err := a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
		if err != nil {
			return err
		}
		if len(page.Rows) == 0 {
			break
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			for _, e := range page.Rows {
				after = e.Version
				if e.Deleted {
					continue
				}
				s := &apppb.Session{}
				if err := proto.Unmarshal(e.Data, s); err != nil {
					slog.Warn("skipping unreadable session during indexing", "session", e.ID)
					continue
				}
				r, err := a.readParentRow(tx, s, !imported)
				if err != nil {
					return err
				}
				rows[s.Id] = r
				q, err := loadQueue(tx, s.Id)
				if err != nil {
					return err
				}
				if q.index.WaitingForSlot || q.index.WaitingForEarlierWork {
					a.scheduleRetry(s.Id, time.Now())
				}
				if sessionRunning(s.State) || q.occupiesSlot() {
					a.slots.ids[s.Id] = false
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if after >= page.Head {
			break
		}
	}
	if err := a.pruneTranslations(ctx, rows); err != nil {
		return err
	}
	return a.restoreParents(ctx, rows, !imported)
}

// recoverTurns looks at every session left running by the last Node: each
// turn is followed again or ended.
func (a *App) recoverTurns(ctx context.Context) error {
	return a.eachEntity(ctx, sessions, func(data []byte) {
		s := &apppb.Session{}
		if proto.Unmarshal(data, s) != nil {
			return
		}
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			a.touch(s.GetId())
		}
		if r := s.GetRetry(); r != nil {
			a.scheduleRetry(s.GetId(), time.UnixMilli(r.GetAtMs()))
		}
		a.recent.note(s.GetAgent(), s.GetProvider(), s.GetModel(), s.GetCreatedMs())
	})
}

// detached says whether t was left running for the next Node, as its
// agent can, rather than ended.
func detached(ctx context.Context, t *turn, err error) bool {
	_, ok := as[Reattacher](t.agent)
	return ok && err != nil && errors.Is(context.Cause(ctx), ErrDetached)
}

// reattaching returns the turn to follow s's latest with, if its agent may
// still be running it.
func (a *App) reattaching(tx state.Tx, s *apppb.Session, agent Agent) (*turn, bool, error) {
	if _, ok := as[Reattacher](agent); !ok || s.GetTurns() == 0 {
		return nil, false, nil
	}
	record, ok, err := loadTurn(tx, s.GetId(), turnID(s.GetTurns()))
	if err != nil || !ok || record.GetOutcome() != nil || receiptless(agent, record) {
		return nil, false, err
	}
	// On the plan the turn started on, which its process still runs with.
	on := s.GetProvider()
	if record.Provider != nil {
		on = record.GetProvider()
	}
	destination, followingPool, err := activePoolTurn(tx, s.GetId(), record.GetId())
	if err != nil {
		return nil, false, err
	}
	if followingPool && on != "" {
		// Never follow an old provider id through a move or a new bridge.
		p, err := loadProvider(tx, on)
		if isNotFound(err) {
			return nil, false, nil
		}
		if err != nil || !poolProvider(p) {
			return nil, false, err
		}
		resolved, err := movedProvider(tx, on)
		if err != nil || resolved != on {
			return nil, false, err
		}
	}
	provider, planless, gone, err := a.startedOn(tx, s, on)
	if err != nil || gone {
		return nil, false, err
	}
	if followingPool && poolDestination(provider) != destination {
		return nil, false, nil
	}
	r := ref(s)
	r.Provider = provider
	a.bridgeEffort(s.GetAgent(), &r)
	managed, err := a.guestManaged(tx, record.GetGuest())
	if err != nil {
		return nil, false, err
	}
	if record.GetGuest() != nil && !managed {
		r.Permission, err = guestPermission(agent, r.Permission)
		if err != nil {
			return nil, false, err
		}
	}
	r.Turn = turnName(s.GetId(), record.GetId())
	r.NativeTurn = record.GetNativeTurn()
	r.Receipt = record.GetReceipt()
	level := runAt(agent, &r)
	rev := s.GetPermissionRevision()
	return &turn{level: level, managed: managed, agent: agent, ref: r, reattach: true, followingPool: followingPool, planless: planless, startRevision: rev, revision: rev, record: record}, true, nil
}
