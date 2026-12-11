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

// PrepareEngine removes abandoned run files, loads the private MAC key and
// starts bounded upkeep of live runs.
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
	root, err := engineRoot(a.Engine)
	if err != nil {
		return err
	}
	a.keptRoot = root
	a.kept = map[string]*keptRun{}
	a.keptRefs = map[string]int{}
	_ = os.RemoveAll(filepath.Join(a.keptRoot, "retry-replay"))
	entries, _ := os.ReadDir(filepath.Join(a.keptRoot, "kept"))
	for _, e := range entries {
		if e.IsDir() && validKeptID(e.Name()) {
			a.keptStore().remove(e.Name())
		}
	}
	if err := a.loadNativeKey(); err != nil {
		a.kept = nil
		return err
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
		a.bridgeRuns().Drop("expired", func(r *run) bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			if r.kept != nil {
				return time.Since(r.kept.Used) > keptTTL
			}
			return r.forked && !r.used.IsZero() && time.Since(r.used) > keptTTL
		})
		a.trimKept()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.keptTimer = nil
		a.sweepKept(time.Now())
		a.scheduleKept()
	})
}

func (a *Agent) removeKept(k *keptRun) {
	delete(a.kept, k.ID)
	if a.keptRefs[k.ID] == 0 {
		a.keptStore().remove(k.ID)
	}
}

func (a *Agent) releaseKeptRef(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.releaseKeptRefLocked(id)
}

func (a *Agent) releaseKeptRefLocked(id string) {
	if a.keptRefs[id] > 1 {
		a.keptRefs[id]--
		return
	}
	delete(a.keptRefs, id)
	if a.kept[id] == nil {
		a.keptStore().remove(id)
	}
}

func (a *Agent) sweepKept(now time.Time) {
	a.trimRetries(now)
	var dormant []*keptRun
	var bytes int64
	for _, k := range a.kept {
		bytes += a.keptStore().size(k.ID)
		if k.active || a.keptRefs[k.ID] > 0 {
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
		a.bridgeRuns().Drop("kept_trimmed", func(r *run) bool { return r.kept != nil && r.kept.ID == k.ID })
		a.mu.Lock()
		a.sweepKept(time.Now())
		a.mu.Unlock()
	}
}
