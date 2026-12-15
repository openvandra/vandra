package claude

import (
	"context"
	"crypto/sha256"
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
	// removed marks an entry whose owning run has closed while side forks
	// still hold keptRefs[ID] > 0; it stays in a.kept for retention accounting
	// until the last reference drops.
	removed bool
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
		if branched != nil {
			a.releaseKeptRefLocked(branched.ID)
		}
		a.mu.Unlock()
		return nil, bridgeconv.Input{}, err
	}
	chosen := branched
	if chosen != nil {
		a.kept[chosen.ID] = chosen
		chosen.active = true
		a.releaseKeptRefLocked(chosen.ID)
	}
	a.sweepKept(time.Now())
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
// then, and the length and SHA-256 digest of its session's transcript then,
// which Claude Code only appends to.
type point struct {
	state    bridgeconv.State
	settings string
	size     int
	digest   [32]byte
}

func readTranscriptPrefix(path string, pt point) ([]byte, bool) {
	if pt.size <= 0 || pt.size > maxNative {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	data := make([]byte, pt.size)
	_, err = io.ReadFull(f, data)
	_ = f.Close()
	if err != nil || sha256.Sum256(data) != pt.digest {
		return nil, false
	}
	return data, true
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

// branch takes back an idle kept run of group, asked as settings, to the
// latest of its stops turn goes on from, where turn does not go on from where
// it is: a request sent again after an answer its requester did not keep.
// Runs waiting on tool calls are left alive for fork unless turn resends that
// exact pending request (after a lost tool_use response), in which case the
// dead pending run is taken back (or discarded if it has no earlier kept stop,
// including stranded pending side forks).
// The run ends; the kept run returned resumes its own session, at that stop,
// its model's cache still warm, holding a handover reference in a.keptRefs
// until the caller installs it in a.kept. nil where none can be resumed.
func (a *Agent) branch(group, settings string, turn *apppb.BridgeTurn) *keptRun {
	// Discard any stranded pending non-kept run (such as a side fork whose
	// tool_use response was lost) before taking back or re-forking.
	var discardedFork bool
	for a.bridgeRuns().Take(group, "branched", func(r *run, id string) bool {
		if r.kept != nil || len(r.conv.Pending()) == 0 || r.settings != settings || !r.conv.Resends(turn) {
			return false
		}
		discardedFork = discardedFork || r.forkKeptID != ""
		slog.Info("bridge pending run discarded on resend", "run", id, "group", shortID(group))
		return true
	}) {
	}
	if discardedFork {
		return nil
	}
	var chosen *keptRun
	a.bridgeRuns().Take(group, "branched", func(r *run, id string) bool {
		if r.kept == nil {
			return false
		}
		waiting := len(r.conv.Pending()) != 0
		if waiting && (r.settings != settings || !r.conv.Resends(turn)) {
			return false
		}
		a.mu.Lock()
		pts := slices.Clone(r.points)
		a.mu.Unlock()
		srcPath := filepath.Join(r.project, r.claude+".jsonl")
		for i, pt := range slices.Backward(pts) {
			if pt.settings != settings && r.settings != settings {
				continue
			}
			back := len(pts) - 1 - i
			conv := bridgeconv.Restore(pt.state)
			if _, ok := conv.Follows(turn); !ok {
				continue
			}
			data, ok := readTranscriptPrefix(srcPath, pt)
			if !ok {
				continue
			}
			a.mu.Lock()
			k := r.kept
			chosen = &keptRun{ID: k.ID, GrantID: k.GrantID, Group: k.Group, Settings: settings, Account: k.Account, Provider: k.Provider, Model: k.Model,
				State: pt.state, Used: time.Now(), Ready: true, data: data}
			if a.keptRefs == nil {
				a.keptRefs = map[string]int{}
			}
			a.keptRefs[k.ID]++
			a.mu.Unlock()
			slog.Info("bridge run taken back", "run", id, "group", shortID(group), "points_back", back)
			return true
		}
		if waiting {
			slog.Info("bridge pending run discarded on resend", "run", id, "group", shortID(group))
			return true
		}
		return false
	})
	return chosen
}

// fork snapshots a live kept run of group (parked on tool calls or currently
// answering) at the latest of its stops that turn follows, without ending or
// mutating that run. Transcript bytes are read and verified while Peek holds
// the pool lock so a concurrent branch cannot take and rewrite the file under
// the read. The caller must release keptRefs[fork.keptID] when the forked run
// closes.
func (a *Agent) fork(group, settings string, turn *apppb.BridgeTurn) *sideFork {
	type match struct {
		keptID  string
		runID   string
		work    string
		project string
		state   bridgeconv.State
		data    []byte
		back    int
		busy    bool
	}
	var best *match
	a.bridgeRuns().Peek(group, func(r *run, id string, busy bool) bool {
		if r.kept == nil {
			return false
		}
		a.mu.Lock()
		keptID := r.kept.ID
		if k := a.kept[keptID]; k == nil || k.removed {
			a.mu.Unlock()
			return false
		}
		pts := slices.Clone(r.points)
		a.mu.Unlock()
		srcPath := filepath.Join(r.project, r.claude+".jsonl")
		for i, pt := range slices.Backward(pts) {
			if pt.settings != settings {
				continue
			}
			back := len(pts) - 1 - i
			if best != nil && back >= best.back {
				break
			}
			conv := bridgeconv.Restore(pt.state)
			if _, ok := conv.Follows(turn); !ok {
				continue
			}
			data, ok := readTranscriptPrefix(srcPath, pt)
			if !ok {
				continue
			}
			a.mu.Lock()
			if k := a.kept[keptID]; k == nil || k.removed {
				a.mu.Unlock()
				return false
			}
			if best != nil {
				a.releaseKeptRefLocked(best.keptID)
			}
			if a.keptRefs == nil {
				a.keptRefs = map[string]int{}
			}
			a.keptRefs[keptID]++
			a.mu.Unlock()
			best = &match{
				keptID:  keptID,
				runID:   id,
				work:    r.work,
				project: r.project,
				state:   pt.state,
				data:    data,
				back:    back,
				busy:    busy,
			}
			break
		}
		return false
	})
	if best == nil {
		return nil
	}
	slog.Info("bridge run forked", "run", best.runID, "group", shortID(group), "points_back", best.back, "busy", best.busy)
	return &sideFork{
		keptID:  best.keptID,
		work:    best.work,
		project: best.project,
		state:   best.state,
		data:    best.data,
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
		if tmp, err := filepath.Glob(filepath.Join(r.work, "claude-*", "*", r.claude)); err == nil {
			for _, dir := range tmp {
				_ = os.RemoveAll(dir)
			}
		}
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
	if r.kept != nil || r.forkKeptID != "" {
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
