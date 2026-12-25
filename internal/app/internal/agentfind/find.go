package agentfind

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/apppb"
)

// maxPath bounds a path a person gives.
const maxPath = 1024

// ErrPath is a path a person gave that cannot name a program here.
var ErrPath = errors.New("not a program's path")

// Find looks for q's programs, the one to prefer first, at most
// MaxCandidates. A chosen path is reported even when it is missing; any
// other is reported only where there is a file. It fails only when ctx
// ends.
func (f *Finder) Find(ctx context.Context, q Query) ([]Observation, error) {
	d := f.search(ctx, q)
	search := d.paths()
	var found []resolved
	seen := map[string]bool{}
	add := func(path string, how apppb.AgentFound) bool {
		if len(found) >= MaxCandidates {
			return false
		}
		if key := f.key(path); !seen[key] {
			seen[key] = true
			found = append(found, f.resolve(ctx, path, how, search, q.Native, q.Selects))
		}
		return true
	}
	if q.Chosen != "" {
		if err := f.validPath(q.Chosen); err != nil {
			found = append(found, f.invalid(q.Chosen, err))
			seen[f.key(q.Chosen)] = true
		} else {
			add(q.Chosen, apppb.AgentFound_AGENT_FOUND_CHOSEN)
		}
	}
	if q.Previous != "" && f.validPath(q.Previous) == nil {
		if _, err := os.Lstat(q.Previous); err == nil {
			add(q.Previous, apppb.AgentFound_AGENT_FOUND_PREVIOUS)
		}
	}
search:
	for _, dir := range d.list {
		for _, name := range q.Names {
			if path, ok := f.inDir(dir.path, name); ok && !add(path, dir.found) {
				break search
			}
		}
	}
	return f.observe(ctx, found, q.LocateOnly)
}

// Observe looks at q.Chosen alone, a path the person gave, as a chosen
// candidate is looked at: whether it is there and can be run, what it
// needs and its version. It fails with ErrPath for a path that cannot
// name a program here, and otherwise only when ctx ends.
func (f *Finder) Observe(ctx context.Context, q Query) (Observation, error) {
	if err := f.validPath(q.Chosen); err != nil {
		return Observation{}, err
	}
	r := f.resolve(ctx, q.Chosen, apppb.AgentFound_AGENT_FOUND_CHOSEN, f.search(ctx, Query{Dirs: q.Dirs}).paths(), q.Native, q.Selects)
	obs, err := f.observe(ctx, []resolved{r}, q.LocateOnly)
	if err != nil {
		return Observation{}, err
	}
	return obs[0], nil
}

// validPath checks a path a person gave: absolute, bounded, and of this
// system.
func (f *Finder) validPath(path string) error {
	switch {
	case len(path) > maxPath || strings.ContainsRune(path, 0):
		return ErrPath
	case !f.abs(path):
		return errors.Join(ErrPath, errors.New("it is not absolute"))
	case f.foreign(path, f.wsl()):
		return errors.Join(ErrPath, errors.New("it is on another system"))
	}
	return nil
}

func (f *Finder) invalid(path string, err error) resolved {
	return resolved{inst: &apppb.AgentInstallation{
		Id: f.installationID(path), Path: path, Found: apppb.AgentFound_AGENT_FOUND_CHOSEN,
		Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE, Problem: err.Error(),
	}}
}

// observe asks the available programs their versions.
func (f *Finder) observe(ctx context.Context, found []resolved, locateOnly bool) ([]Observation, error) {
	obs := make([]Observation, len(found))
	var wg sync.WaitGroup
	for i, r := range found {
		obs[i] = Observation{Installation: r.inst, Fingerprint: r.fingerprint}
		if !locateOnly && r.inst.Availability == apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			wg.Go(func() { r.inst.Version = f.version(ctx, r) })
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return obs, nil
}
