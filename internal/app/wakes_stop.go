package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// wakeStops are the processes being stopped with their wakeups, by
// session: written with the note that says so, and there until it is known
// whether they ended, as after a Node that ended midway.
const wakeStops = "wake-stops"

// wakeStop is one of them. Turn is the turn that has the note, and Before
// what it said until then.
type wakeStop struct {
	Session string `json:"session"`
	Turn    string `json:"turn"`
	Pid     int    `json:"pid"`
	Before  []byte `json:"before,omitempty"`
}

// wakesWhy is why a process is not kept for its wakeups, with the most
// that are where there are too many.
type wakesWhy struct {
	reason apppb.WakeupsStopReason
	most   int
}

var (
	errWakesSoon      = errors.New("a wakeup is about to fire")
	errWakesUnsettled = errors.New("whether an earlier stop ended the process is not known yet")
)

// stopWaking stops session id's process, kept for its wakeups alone, for
// why, once the session says so: if that cannot be written it is not
// stopped, and what was written is taken back if it goes on running.
func (a *App) stopWaking(ctx context.Context, id string, why wakesWhy, l *lease) error {
	st, stops := as[Stopping](l.Agent)
	running, lists := as[Running](l.Agent)
	if !stops || !lists {
		return nil
	}
	procs, err := processesSoon(ctx, running)
	if err != nil {
		return err
	}
	p := procs[id]
	if !wakingOnly(p) {
		return nil
	}
	if err := a.settleWakeStop(ctx, id, procs, nil); err != nil {
		return err
	}
	var r SessionRef
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		s, record, err := lastRecord(tx, id)
		if err != nil {
			return err
		}
		if err := requireIdleProcess(l.Agent, s); err != nil {
			return err
		}
		if wakesSoon(p, lastRunOf(s, record), time.Now()) {
			return errWakesSoon
		}
		r = ref(s)
		stop := wakeStop{Session: id, Turn: record.GetId(), Pid: p.Pid}
		if n := record.GetOutcome().GetNote(); n != nil {
			if stop.Before, err = proto.Marshal(n); err != nil {
				return err
			}
		}
		b, err := json.Marshal(stop)
		if err != nil {
			return err
		}
		if err := tx.Put(wakeStops, id, b); err != nil {
			return err
		}
		return putNote(tx, s, record, stoppedNote(p, why, time.Now()))
	})
	if err != nil {
		return err
	}
	slog.Info("a process kept for its wakeups is stopped", "session", id, "wakes", p.Wakes, "why", why.reason)
	err = st.StopSession(ctx, r)
	if err != nil {
		// It may yet end: settleWakeStops looks again in a while.
		return err
	}
	return a.srv.Update(ctx, func(tx state.Tx) error { return tx.Delete(wakeStops, id) })
}

// settleWakeStop makes what session id says of its wakeups true, if a stop
// of its process was left undecided: with the same process still among
// procs it no longer says they were stopped. procs has none
// of the silent agents'.
func (a *App) settleWakeStop(ctx context.Context, id string, procs map[string]Process, silent map[string]bool) error {
	var stop *wakeStop
	var r SessionRef
	var agent string
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		stop = nil
		b, ok, err := tx.Get(wakeStops, id)
		if err != nil || !ok {
			return err
		}
		stop = &wakeStop{}
		if err := json.Unmarshal(b, stop); err != nil {
			return err
		}
		s, err := loadSession(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err == nil {
			r, agent = ref(s), s.GetAgent()
		}
		return err
	}); err != nil || stop == nil {
		return err
	}
	p, listed := procs[id]
	runs := listed && p.Pid == stop.Pid
	if listed && !runs && p.Carries && r.ID != "" {
		// Left by an earlier Node and not taken on: listed by the id of its
		// holder, it may well be the one that was to stop.
		return errWakesUnsettled
	}
	if !listed && r.ID != "" {
		gen := a.gens.currentOf(agent)
		if gen == nil || silent[agent] {
			return errWakesUnsettled
		}
		asking, cancel := context.WithTimeout(ctx, processesAsk)
		defer cancel()
		if d, ok := as[Dormancy](gen.Agent); !ok || !d.Dormant(asking, r) {
			return errWakesUnsettled
		}
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		if err := tx.Delete(wakeStops, id); err != nil || !runs || r.ID == "" {
			return err
		}
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		record, ok, err := loadTurn(tx, id, stop.Turn)
		if err != nil || !ok || record.GetOutcome() == nil {
			return err
		}
		var before *apppb.TurnNote
		if len(stop.Before) > 0 {
			before = &apppb.TurnNote{}
			if err := proto.Unmarshal(stop.Before, before); err != nil {
				return err
			}
		}
		return putNote(tx, s, record, before)
	})
}

// settleWakeStops settles what stops of processes were left undecided, but
// for those under way.
func (a *App) settleWakeStops(ctx context.Context) error {
	var ids []string
	if err := a.readRows(ctx, wakeStops, func(b []byte) error {
		var stop wakeStop
		if err := json.Unmarshal(b, &stop); err != nil {
			// It keeps none of the others from being settled.
			slog.Warn("a stop left undecided cannot be read", "error", err)
			return nil
		}
		ids = append(ids, stop.Session)
		return nil
	}); err != nil || len(ids) == 0 {
		return err
	}
	all := map[string]Process{}
	silent, failed := a.askProcesses(ctx, func(_ *generation, procs map[string]Process) { maps.Copy(all, procs) })
	for _, id := range ids {
		if a.stopAsked(id) || a.stopBusy(id) {
			continue
		}
		if err := a.settleWakeStop(ctx, id, all, silent); err != nil && !errors.Is(err, errWakesUnsettled) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}
