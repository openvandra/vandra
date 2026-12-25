package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// startSlack is how far before its process's listed start a task may seem
// to start and still be its: the start is listed to the second.
const startSlack = time.Second

var errBackgroundInit = errors.New("background initialization failed, retry later")

// backgroundLoop keeps Session.background as the sessions' transcripts and
// the processes running them have it, and Session.title as their agents
// name them there, until ctx ends: a task runs from
// the result that started it until news of its end, or until the process
// that runs it is gone.
func (a *App) backgroundLoop(ctx context.Context) {
	shown := map[string]struct{}{}
	seen := map[string]*[]*apppb.Subagent{}
	for {
		clear(shown)
		err := a.eachEntity(ctx, sessions, func(b []byte) {
			s := &apppb.Session{}
			if proto.Unmarshal(b, s) == nil && (len(s.GetBackground()) > 0 || anyRunning(s.GetSubagents())) {
				shown[s.GetId()] = struct{}{}
			}
		})
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		slog.Warn("background initialization failed, retrying")
		retry := time.After(5 * time.Second)
	waiting:
		for {
			select {
			case <-ctx.Done():
				return
			case reply := <-a.backgroundCheck:
				reply <- errBackgroundInit
			case <-retry:
				break waiting
			}
		}
	}
	t := time.NewTicker(elsewhereEvery)
	defer t.Stop()
	var check chan error
	for {
		if err := a.publishTitles(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("agents' titles not given", "error", err)
		}
		err := a.publishBackground(ctx, shown, seen)
		if err != nil && ctx.Err() == nil {
			slog.Warn("background tasks not shown", "error", err)
		}
		tasked := maps.Clone(shown)
		a.tasked.Store(&tasked)
		if check != nil {
			check <- err
			check = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.backgroundPoke:
		case check = <-a.backgroundCheck:
		}
	}
}

// refreshBackground waits for a pass that starts after the last lease
// ends, so it includes the transcript snapshot published by that turn.
func (a *App) refreshBackground(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	select {
	case a.backgroundCheck <- done:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// taskState says whether session id has background tasks running: shown
// with some, or with some in its transcript as last read. It is known
// once the transcript has been read; until then the transcript is read
// soon, for an answer to come.
func (a *App) taskState(id string) (tasked, known bool) {
	if shown := a.tasked.Load(); shown != nil {
		if _, ok := (*shown)[id]; ok {
			return true, true
		}
	}
	tasks, subs, indexed := a.transcripts.tasks(id)
	if !indexed {
		a.readTasksSoon(id)
		return false, false
	}
	if len(tasks) == 0 && !anyRunning(subs) {
		return false, true
	}
	if outlived := a.outlived.Load(); outlived != nil {
		if was, ok := (*outlived)[id]; ok && was == a.transcripts.taskSnapshot(id) {
			return false, true
		}
	}
	return true, true
}

// readTasksSoon has session id's transcript read, for whether it has
// background tasks running to be known; asked too often at once, it is
// asked again later.
func (a *App) readTasksSoon(id string) {
	select {
	case a.taskReads <- id:
	default:
	}
}

// taskReadLoop reads the transcripts readTasksSoon asks for, until ctx
// ends.
func (a *App) taskReadLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-a.taskReads:
			if _, _, indexed := a.transcripts.tasks(id); indexed {
				continue
			}
			if err := a.transcripts.warm(ctx, id); err != nil && ctx.Err() == nil {
				slog.Debug("transcript not read for its tasks", "session", id, "error", err)
			}
			a.pokeBackground()
		}
	}
}

// Pruner is an Agent that ends processes at rest to make room for others,
// and with them their sessions' background tasks.
type Pruner interface {
	// PruneAround has it ask tasked whether a session has background
	// tasks running, sparing those that do while it can; tasked does not
	// block. known says the answer comes from the session's transcript:
	// until it has been read, a session may have tasks it says nothing of.
	PruneAround(tasked func(id string) (tasked, known bool))
}

// pokeBackground asks the background loop to look again now.
func (a *App) pokeBackground() {
	select {
	case a.backgroundPoke <- struct{}{}:
	default:
	}
}

// publishBackground sets background and subagents on the sessions whose
// transcripts have tasks running or subagents not yet in seen, and on
// those shown with some running, then keeps in shown those left with some
// running, and in seen the subagents taken.
func (a *App) publishBackground(ctx context.Context, shown map[string]struct{}, seen map[string]*[]*apppb.Subagent) error {
	a.transcripts.endSubagents(a.subagentEnds(ctx, a.transcripts.subagents()))
	a.readSubagentModels(ctx)
	// Taken first, a snapshot is no newer than what is judged below.
	snapshots := a.transcripts.taskSnapshots()
	tracked := a.transcripts.background()
	subs := a.transcripts.subagents()
	fresh := map[string]*[]*apppb.Subagent{}
	for id, p := range subs {
		if seen[id] != p {
			fresh[id] = p
		}
	}
	if len(tracked) == 0 && len(fresh) == 0 && len(shown) == 0 {
		return nil
	}
	live := a.liveSessions(ctx)
	next := map[string]struct{}{}
	outlived := map[string]taskSnapshot{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(next)
		clear(outlived)
		check := func(id string) error {
			s, err := loadSession(tx, id)
			if err != nil {
				// Gone since: nothing to show.
				return nil
			}
			base, ok := tracked[id]
			indexed := a.transcripts.indexed(id)
			if !ok && !indexed {
				// Not read since: what was shown, as long as its process runs.
				base = s.GetBackground()
			}
			want := stillRunning(base, live, s)
			var known []*apppb.Subagent
			if p, ok := subs[id]; ok {
				known = *p
			} else if !indexed {
				known = s.GetSubagents()
			}
			wantSubs := subagentsNow(known, want, s)
			if len(want) > 0 || anyRunning(wantSubs) {
				next[id] = struct{}{}
			} else if _, runs := live[s.GetAgent()][s.GetNative()]; runs && indexed {
				outlived[id] = snapshots[id]
			}
			same := func(x, y proto.Message) bool { return proto.Equal(x, y) }
			if slices.EqualFunc(s.GetBackground(), want, func(x, y *apppb.BackgroundTask) bool { return same(x, y) }) &&
				slices.EqualFunc(s.GetSubagents(), wantSubs, func(x, y *apppb.Subagent) bool { return same(x, y) }) {
				return nil
			}
			s.Background, s.Subagents = want, wantSubs
			return saveSession(tx, s)
		}
		checked := map[string]struct{}{}
		for _, ids := range []map[string]struct{}{keys(tracked), keys(fresh), shown} {
			for id := range ids {
				if _, ok := checked[id]; ok {
					continue
				}
				checked[id] = struct{}{}
				if err := check(id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		a.outlived.Store(&outlived)
		clear(shown)
		for id := range next {
			shown[id] = struct{}{}
		}
		clear(seen)
		maps.Copy(seen, subs)
	}
	return err
}

// keys are m's.
func keys[V any](m map[string]V) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for k := range m {
		out[k] = struct{}{}
	}
	return out
}

// liveSessions asks each Tasking agent which sessions a process runs and
// since when, by agent id and native id. An agent left out is not
// Tasking, or failed to say.
func (a *App) liveSessions(ctx context.Context) map[string]map[string]time.Time {
	out := map[string]map[string]time.Time{}
	for _, o := range a.offeredNow() {
		t, ok := as[Tasking](o.Agent)
		if !ok {
			continue
		}
		if live, err := t.Live(ctx); err == nil {
			out[o.ID] = live
		}
	}
	return out
}

// stillRunning are those of tasks the process running s now runs: none
// without one, and only those it started. Tasks of an agent that cannot
// say which processes run are taken as running.
func stillRunning(tasks []*apppb.BackgroundTask, live map[string]map[string]time.Time, s *apppb.Session) []*apppb.BackgroundTask {
	procs, ok := live[s.GetAgent()]
	if !ok {
		return tasks
	}
	since, ok := procs[s.GetNative()]
	if !ok {
		return nil
	}
	var out []*apppb.BackgroundTask
	for _, t := range tasks {
		if since.IsZero() || t.GetSinceMs() == 0 || t.GetSinceMs() >= since.Add(-startSlack).UnixMilli() {
			out = append(out, t)
		}
	}
	return out
}
