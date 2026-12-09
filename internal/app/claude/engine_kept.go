package claude

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

type keptRun struct {
	ID, Group, Settings string
	State               bridgeconv.State
	Used                time.Time
	Ready               bool
	active              bool
}

func (a *Agent) startKeptRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, key, settings, group string) (*run, bridgeconv.Input, error) {
	if !caller.KeepTranscripts || a.Engine == "" {
		return a.startRun(ctx, p, turn, model, key, settings)
	}
	a.mu.Lock()
	if err := a.loadKept(); err != nil {
		a.mu.Unlock()
		return nil, bridgeconv.Input{}, err
	}
	a.sweepKept(time.Now())
	var chosen *keptRun
	for _, k := range a.kept {
		if k.active || !k.Ready || k.Group != group || k.Settings != settings {
			continue
		}
		conv := bridgeconv.Restore(k.State)
		if _, ok := conv.Follows(turn); ok && (chosen == nil || k.Used.After(chosen.Used)) {
			chosen = k
		}
	}
	if chosen == nil {
		chosen = &keptRun{ID: newID(), Group: group, Settings: settings, Used: time.Now()}
		a.kept[chosen.ID] = chosen
	}
	chosen.active = true
	a.mu.Unlock()
	r, in, err := a.launchRun(ctx, p, turn, model, key, settings, chosen)
	if err != nil {
		a.mu.Lock()
		a.removeKept(chosen)
		a.mu.Unlock()
		// A missing or damaged native session changes cache reuse, never authority.
		if ctx.Err() == nil {
			return a.startRun(ctx, p, turn, model, key, settings)
		}
	}
	return r, in, err
}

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
		if !k.Ready {
			a.removeKept(k)
		}
		a.sweepKept(time.Now())
	}
	return nil
}

// beginKept invalidates the on-disk checkpoint before input is sent. A crash
// during an answer must never resume native history past the caller's state.
func (a *Agent) beginKept(r *run) error {
	if r.kept == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r.kept.Ready = false
	return a.keptStore().save(r.kept)
}

func (a *Agent) saveKept(r *run) error {
	if r.kept == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := r.kept
	k.State, k.Settings, k.Used = r.conv.State(), r.settings, time.Now()
	// A cold native resume repairs parked tool calls with interrupted results.
	// Reconstruct those runs to give the model the caller's actual results.
	k.Ready = len(k.State.Pending) == 0
	return a.keptStore().save(k)
}

func (r *run) nativeCheckpointReady() bool {
	if r.kept == nil {
		return false
	}
	a := r.retryOwner
	a.mu.Lock()
	defer a.mu.Unlock()
	return r.kept.Ready
}
