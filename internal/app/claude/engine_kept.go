package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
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
	data   []byte
	origin string
	digest [32]byte
}

func (a *Agent) startKeptRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings, group, identity string) (*run, bridgeconv.Input, error) {
	if a.Engine == "" || identity == "" {
		return a.startRun(ctx, p, turn, model, key, settings)
	}
	branched := a.branch(group, caller.GrantID, settings, turn)
	if branched == nil {
		if fork := a.fork(group, caller.GrantID, settings, turn); fork != nil {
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
		if chosen == nil && why == "mac" && len(turn.SealKey) == 32 && caller.Session != "" && turn.Conversation != "" && slices.Contains(a.LegacyIDs, bindingID(turn.GetNative())) {
			chosen = a.claimLegacy(turn.Native, legacyRequest{caller.GrantID, group, identity, settings, model, nativeProvider(p), time.Now()})
			if chosen == nil {
				slog.Info("legacy claim refused")
			} else {
				why = "legacy"
			}
		}
		if chosen != nil {
			conv := bridgeconv.Restore(chosen.State)
			if _, ok := conv.Follows(turn); !ok {
				chosen, why = nil, "follows"
			}
		}
		if chosen != nil && chosen.data == nil && len(turn.GetNative().GetData()) == 0 {
			if chosen = a.openSealed(chosen, turn); chosen == nil {
				why = "live"
			}
		}
		if chosen != nil && !a.checkpointReady(chosen, turn) {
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

// A legacy claim or the vault already supplied the prefix; otherwise the
// requester sent it, or must.
func (a *Agent) checkpointReady(k *keptRun, turn *apppb.BridgeTurn) bool {
	return k.data != nil || len(turn.GetNative().GetData()) != 0
}

// openSealed reads k's sealed snapshot for a bare reference. Called under
// mu, it releases mu for the read, holding k's ID instead, and returns
// nil if the ID went live meanwhile.
func (a *Agent) openSealed(k *keptRun, turn *apppb.BridgeTurn) *keptRun {
	switch {
	case a.Vault == "":
		return k
	case len(turn.SealKey) != 32:
		slog.Info("seal", "outcome", "miss", "reason", "no_key")
		return k
	case !a.sealAvailable(k.ID):
		slog.Info("seal", "outcome", "miss", "reason", "uncertain")
		return k
	}
	release := a.holdID(k.ID)
	a.mu.Unlock()
	data := a.readSealFile(snapshot(k, turn.Native.Binding, turn.Native.Size), turn.SealKey, k.digest)
	a.mu.Lock()
	release()
	if a.engineSessions[k.ID] || a.kept[k.ID] != nil || a.keptRefs[k.ID] > 0 || !a.sealAvailable(k.ID) {
		clear(data)
		return nil
	}
	if data == nil {
		slog.Info("seal", "outcome", "failed", "reason", "open_failed")
		return k
	}
	slog.Info("seal", "outcome", "hit")
	k.data, k.origin = data, "sealed"
	return k
}

// holdID serializes vault reads of one ID, with no lock held for others.
// Called under mu; the returned func too.
func (a *Agent) holdID(id string) func() {
	if a.idLocks == nil {
		a.idLocks = map[string]*idLock{}
	}
	l := a.idLocks[id]
	if l == nil {
		l = &idLock{}
		a.idLocks[id] = l
	}
	l.users++
	a.mu.Unlock()
	l.mu.Lock()
	a.mu.Lock()
	return func() {
		l.mu.Unlock()
		if l.users--; l.users == 0 {
			delete(a.idLocks, id)
		}
	}
}

type idLock struct {
	mu    sync.Mutex
	users int
}

// bindingID is the run a checkpoint reference names, "" if none.
func bindingID(n *apppb.BridgeNative) string {
	var b struct{ ID string }
	if n == nil || json.Unmarshal(n.GetBinding(), &b) != nil {
		return ""
	}
	return b.ID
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
