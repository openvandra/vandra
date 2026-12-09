package claude

import (
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	keptTTL      = time.Hour + 5*time.Minute
	maxKept      = 64
	maxKeptBytes = 256 << 20
)

func (a *Agent) keptStore() keptStore {
	root := a.keptRoot
	if root == "" {
		root = a.Engine
	}
	return keptStore{root: root, projects: a.Projects}
}

// PrepareEngine sweeps dormant runs at plugin startup and starts bounded upkeep.
func (a *Agent) PrepareEngine() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loadKept()
}

// loadKept and sweepKept are called with mu held.
func (a *Agent) loadKept() error {
	if a.kept != nil || a.Engine == "" {
		return nil
	}
	if err := os.MkdirAll(a.Engine, 0o700); err != nil {
		return err
	}
	root, err := filepath.Abs(a.Engine)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	a.keptRoot = root
	a.kept = map[string]*keptRun{}
	for _, k := range a.keptStore().load() {
		a.kept[k.ID] = k
	}
	a.sweepKept(time.Now())
	a.scheduleKept()
	return nil
}

func (a *Agent) scheduleKept() {
	if a.closing || a.keptTimer != nil {
		return
	}
	a.keptTimer = time.AfterFunc(time.Minute, func() {
		// Drop holds the pool lock, so it may only acquire mu, never the reverse.
		a.bridgeRuns().Drop(func(r *run) bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return r.kept != nil && time.Since(r.kept.Used) > keptTTL
		})
		a.trimKept()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.keptTimer = nil
		a.sweepKept(time.Now())
		a.scheduleKept()
	})
}

func (a *Agent) removeKept(k *keptRun) { a.keptStore().remove(k.ID); delete(a.kept, k.ID) }

func (a *Agent) sweepKept(now time.Time) {
	var dormant []*keptRun
	var bytes int64
	for _, k := range a.kept {
		bytes += a.keptStore().size(k.ID)
		if k.active {
			continue
		}
		if now.Sub(k.Used) > keptTTL {
			bytes -= a.keptStore().size(k.ID)
			a.removeKept(k)
			continue
		}
		dormant = append(dormant, k)
	}
	slices.SortFunc(dormant, func(x, y *keptRun) int { return x.Used.Compare(y.Used) })
	for _, k := range dormant {
		if len(a.kept) <= maxKept && bytes <= maxKeptBytes {
			break
		}
		bytes -= a.keptStore().size(k.ID)
		a.removeKept(k)
	}
}

// trimKept runs after a pool release: dormant data goes first, then idle live
// runs, in use order. Busy processes remain subject to the pool's own bound.
func (a *Agent) trimKept() {
	a.mu.Lock()
	a.sweepKept(time.Now())
	var runs []*keptRun
	for _, k := range a.kept {
		runs = append(runs, k)
	}
	slices.SortFunc(runs, func(x, y *keptRun) int { return x.Used.Compare(y.Used) })
	a.mu.Unlock()
	for _, k := range runs {
		a.mu.Lock()
		var bytes int64
		for id := range a.kept {
			bytes += a.keptStore().size(id)
		}
		fits := len(a.kept) <= maxKept && bytes <= maxKeptBytes
		a.mu.Unlock()
		if fits {
			break
		}
		// A busy oldest run cannot be ended; try the next idle one instead.
		a.bridgeRuns().Drop(func(r *run) bool { return r.kept != nil && r.kept.ID == k.ID })
		a.mu.Lock()
		a.sweepKept(time.Now())
		a.mu.Unlock()
	}
}
