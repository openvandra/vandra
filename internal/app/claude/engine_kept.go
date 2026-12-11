package claude

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

var errNativeNeeded = errors.New("claude: native checkpoint needed")

type keptRun struct {
	ID, Group, GrantID, Settings, Account, Provider, Model string
	State                                                  bridgeconv.State
	Used                                                   time.Time
	Ready                                                  bool
	active                                                 bool
	// data is the session's transcript to resume, where a run of this
	// Exit's own was taken back to an earlier point; else the requester's
	// checkpoint is.
	data []byte
}

func (a *Agent) startKeptRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings, group, identity string) (*run, bridgeconv.Input, error) {
	if a.Engine == "" || identity == "" {
		return a.startRun(ctx, p, turn, model, key, settings)
	}
	branched := a.branch(group, settings, turn)
	if branched == nil {
		if fork := a.fork(group, settings, turn); fork != nil {
			r, in, err := a.launchRun(ctx, p, turn, model, key, settings, nil, fork)
			if err != nil && ctx.Err() == nil {
				slog.Info("bridge fork not launched", "group", shortID(group))
				return a.startRun(ctx, p, turn, model, key, settings)
			}
			return r, in, err
		}
	}
	a.mu.Lock()
	if err := a.loadKept(); err != nil {
		a.mu.Unlock()
		return nil, bridgeconv.Input{}, err
	}
	a.sweepKept(time.Now())
	chosen := branched
	if chosen == nil {
		var why string
		chosen, why = a.openNative(turn.GetNative(), group, identity, settings, model, nativeProvider(p), caller.GrantID)
		if chosen != nil {
			conv := bridgeconv.Restore(chosen.State)
			if _, ok := conv.Follows(turn); !ok {
				chosen, why = nil, "follows"
			}
		}
		if chosen != nil && len(turn.GetNative().GetData()) == 0 {
			a.mu.Unlock()
			slog.Info("bridge checkpoint needed", "group", shortID(group))
			return nil, bridgeconv.Input{}, errNativeNeeded
		}
		if why != "" {
			outcome := "accepted"
			if chosen == nil {
				outcome = "rejected"
			}
			slog.Info("bridge checkpoint "+outcome, "group", shortID(group), "reason", why)
		}
	}
	if chosen == nil {
		chosen = &keptRun{ID: newID(), GrantID: caller.GrantID, Group: group, Settings: settings, Account: identity, Provider: nativeProvider(p), Model: model, Used: time.Now()}
	}
	a.kept[chosen.ID] = chosen
	chosen.active = true
	a.mu.Unlock()
	r, in, err := a.launchRun(ctx, p, turn, model, key, settings, chosen, nil)
	if err != nil {
		a.mu.Lock()
		a.removeKept(chosen)
		a.mu.Unlock()
		// A missing or damaged native session changes cache reuse, never authority.
		if ctx.Err() == nil {
			slog.Info("bridge checkpoint not launched", "group", shortID(group), "resumed", chosen.Ready)
			return a.startRun(ctx, p, turn, model, key, settings)
		}
	}
	return r, in, err
}

// maxPoints bounds the stops a run keeps to be taken back to.
const maxPoints = 4

// point is where a run stopped: what it had been given, its settings digest
// then, and the length of its session's transcript then, which Claude Code
// only appends to.
type point struct {
	state    bridgeconv.State
	settings string
	size     int
}

// sideFork holds a non-destructive snapshot of a live kept run's transcript
// up to an earlier stop, sharing its working folder so forked side queries
// (such as auto-mode checks or /btw) reuse the prompt cache without killing
// the live run.
type sideFork struct {
	keptID  string
	work    string
	project string
	state   bridgeconv.State
	data    []byte
}

// branch takes back an idle between-turns run of group, asked as settings,
// to the latest of its stops turn goes on from, where turn does not go on
// from where it is: a request sent again after an answer its requester did
// not keep. Runs waiting on tool calls are left alive for fork instead. The
// run ends; the kept run returned resumes its own session, at that stop,
// its model's cache still warm. nil where none is.
func (a *Agent) branch(group, settings string, turn *apppb.BridgeTurn) *keptRun {
	var chosen *keptRun
	a.bridgeRuns().Take(group, "branched", func(r *run, id string) bool {
		if r.kept == nil || len(r.conv.Pending()) != 0 {
			return false
		}
		a.mu.Lock()
		pts := slices.Clone(r.points)
		a.mu.Unlock()
		for i, pt := range slices.Backward(pts) {
			if pt.settings != settings {
				continue
			}
			back := len(pts) - 1 - i
			conv := bridgeconv.Restore(pt.state)
			if _, ok := conv.Follows(turn); !ok {
				continue
			}
			f, err := os.Open(filepath.Join(r.project, r.claude+".jsonl"))
			if err != nil {
				return false
			}
			data := make([]byte, pt.size)
			_, err = io.ReadFull(f, data)
			_ = f.Close()
			if err != nil {
				return false
			}
			a.mu.Lock()
			k := r.kept
			chosen = &keptRun{ID: k.ID, GrantID: k.GrantID, Group: k.Group, Settings: k.Settings, Account: k.Account, Provider: k.Provider, Model: k.Model,
				State: pt.state, Used: time.Now(), Ready: true, data: data}
			a.mu.Unlock()
			slog.Info("bridge run taken back", "run", id, "group", shortID(group), "points_back", back)
			return true
		}
		return false
	})
	return chosen
}

// fork snapshots a live kept run of group (parked on tool calls or currently
// answering) at the latest of its stops that turn follows, without ending or
// mutating that run. The caller must release keptRefs[fork.keptID] when the
// forked run closes.
func (a *Agent) fork(group, settings string, turn *apppb.BridgeTurn) *sideFork {
	type match struct {
		keptID  string
		runID   string
		srcPath string
		work    string
		project string
		pt      point
		back    int
		busy    bool
	}
	var best *match
	a.bridgeRuns().Peek(group, func(r *run, id string, busy bool) bool {
		if r.kept == nil {
			return false
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		keptID := r.kept.ID
		if a.kept[keptID] == nil {
			return false
		}
		for i, pt := range slices.Backward(r.points) {
			if pt.settings != settings {
				continue
			}
			back := len(r.points) - 1 - i
			conv := bridgeconv.Restore(pt.state)
			if _, ok := conv.Follows(turn); !ok {
				continue
			}
			if best == nil || back < best.back {
				if best != nil {
					a.releaseKeptRefLocked(best.keptID)
				}
				if a.keptRefs == nil {
					a.keptRefs = map[string]int{}
				}
				a.keptRefs[keptID]++
				best = &match{
					keptID:  keptID,
					runID:   id,
					srcPath: filepath.Join(r.project, r.claude+".jsonl"),
					work:    r.work,
					project: r.project,
					pt:      pt,
					back:    back,
					busy:    busy,
				}
			}
			break
		}
		return false
	})
	if best == nil {
		return nil
	}

	f, err := os.Open(best.srcPath)
	if err != nil {
		a.releaseKeptRef(best.keptID)
		return nil
	}
	data := make([]byte, best.pt.size)
	_, err = io.ReadFull(f, data)
	_ = f.Close()
	if err != nil {
		a.releaseKeptRef(best.keptID)
		return nil
	}
	slog.Info("bridge run forked", "run", best.runID, "group", shortID(group), "points_back", best.back, "busy", best.busy)
	return &sideFork{
		keptID:  best.keptID,
		work:    best.work,
		project: best.project,
		state:   best.pt.state,
		data:    data,
	}
}

func (a *Agent) holdFork(r *run, fork *sideFork) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r.work = fork.work
	r.project = fork.project
	r.claude = newID()
	if a.engineFolders == nil {
		a.engineFolders, a.engineSessions = map[string]int{}, map[string]bool{}
	}
	project := filepath.Base(r.project)
	a.engineFolders[project]++
	a.engineSessions[r.claude] = true
	r.cleanup = func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.engineSessions, r.claude)
		if a.engineFolders[project]--; a.engineFolders[project] <= 0 {
			delete(a.engineFolders, project)
		}
		_ = os.Remove(filepath.Join(r.project, r.claude+".jsonl"))
		_ = os.RemoveAll(filepath.Join(r.project, r.claude))
		_ = os.Remove(filepath.Join(a.Engine, "retry-replay", r.retryKey+".json"))
		a.releaseKeptRefLocked(fork.keptID)
		a.sweepKept(time.Now())
	}
}

func shortID(digest string) string { return digest[:min(len(digest), 8)] }

func (a *Agent) holdKept(r *run) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := r.kept
	r.dir = a.keptStore().dir(k.ID)
	r.work = filepath.Join(r.dir, "work")
	r.project = a.keptStore().link(k.ID)
	r.claude = k.ID
	project := filepath.Join(r.dir, "project")
	for _, d := range []string{r.work, project, a.Projects} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	if target, err := os.Readlink(r.project); errors.Is(err, fs.ErrNotExist) {
		if err := os.Symlink(project, r.project); err != nil {
			return err
		}
	} else if err != nil || target != project {
		return errors.New("claude: retained project is not the engine's link")
	}
	if a.engineFolders == nil {
		a.engineFolders, a.engineSessions = map[string]int{}, map[string]bool{}
	}
	a.engineFolders[filepath.Base(r.project)]++
	a.engineSessions[r.claude] = true
	r.cleanup = func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.engineSessions, r.claude)
		project := filepath.Base(r.project)
		if a.engineFolders[project]--; a.engineFolders[project] <= 0 {
			delete(a.engineFolders, project)
		}
		k.active = false

		a.removeKept(k)
		a.sweepKept(time.Now())
	}
	return nil
}

// beginKept ensures a partial or cancelled turn cannot be exported, and
// marks the run used: one going on through tool calls, never ending a
// turn, is not expired or trimmed as idle.
func (a *Agent) beginKept(r *run) error {
	r.assistantUUID = ""
	if r.kept != nil || r.forked {
		now := time.Now()
		a.mu.Lock()
		r.used = now
		if r.kept != nil {
			r.kept.Ready, r.kept.Used = false, now
		}
		a.mu.Unlock()
	}
	return nil
}

// nativeCheckpointReady tells whether r's session is between turns, its
// checkpoint ready: its process may finish writing before it ends. One
// waiting on calls is killed, as their results will not come.
func (r *run) nativeCheckpointReady() bool {
	if r.kept == nil {
		return false
	}
	a := r.retryOwner
	a.mu.Lock()
	defer a.mu.Unlock()
	return r.kept.Ready && len(r.kept.State.Pending) == 0
}
