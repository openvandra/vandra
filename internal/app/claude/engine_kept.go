package claude

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

var errNativeNeeded = errors.New("claude: native checkpoint needed")

type keptRun struct {
	ID, Group, Settings, Account, Provider, Model string
	State                                         bridgeconv.State
	Used                                          time.Time
	Ready                                         bool
	active                                        bool
}

func (a *Agent) startKeptRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings, group, identity string) (*run, bridgeconv.Input, error) {
	if a.Engine == "" || identity == "" {
		return a.startRun(ctx, p, turn, model, key, settings)
	}
	a.mu.Lock()
	if err := a.loadKept(); err != nil {
		a.mu.Unlock()
		return nil, bridgeconv.Input{}, err
	}
	a.sweepKept(time.Now())
	chosen, why := a.openNative(turn.GetNative(), group, identity, settings, model, nativeProvider(p))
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
	if chosen == nil {
		chosen = &keptRun{ID: newID(), Group: group, Settings: settings, Account: identity, Provider: nativeProvider(p), Model: model, Used: time.Now()}
	}
	a.kept[chosen.ID] = chosen
	chosen.active = true
	a.mu.Unlock()
	r, in, err := a.launchRun(ctx, p, turn, model, key, settings, chosen)
	if err != nil {
		a.mu.Lock()
		a.removeKept(chosen)
		a.mu.Unlock()
		// A missing or damaged native session changes cache reuse, never authority.
		if ctx.Err() == nil {
			slog.Info("bridge checkpoint not launched", "group", shortID(group), "resumed", chosen.Ready, "error", err)
			return a.startRun(ctx, p, turn, model, key, settings)
		}
	}
	return r, in, err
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
		delete(a.engineFolders, filepath.Base(r.project))
		k.active = false
		_ = os.Remove(filepath.Join(a.Engine, "retry-replay", r.retryKey+".json"))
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
	if r.kept != nil {
		a.mu.Lock()
		r.kept.Ready, r.kept.Used = false, time.Now()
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
