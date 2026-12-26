package claude

import (
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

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
		clear(data)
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

func (f *sideFork) clear() {
	clear(f.data)
	f.data = nil
}

// A prefix is pinned only for the read, or handed over to a new run.
// The mutable state of a busy conversation is never inspected.
type prefixSource struct {
	run                     *run
	id, work, project, path string
	points                  []point
	served                  int
	waiting                 bool
}

func (a *Agent) sources(group, grant, settings, request string, take bool) []prefixSource {
	var sources []prefixSource
	a.bridgeRuns().Peek(group, func(r *run, id string, busy bool) bool {
		if r.kept == nil || r.kept.GrantID != grant {
			return false
		}
		src := prefixSource{run: r, id: id, work: r.work, project: r.project, path: filepath.Join(r.project, r.claude+".jsonl")}
		if take {
			if busy || r.settings != settings {
				return false
			}
			src.served = r.served
			src.waiting = len(r.conv.Pending()) != 0
			if src.waiting && !r.conv.Resends(request) {
				return false
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		k := r.kept
		if a.kept[k.ID] == k && !k.removed {
			a.keptRefs[k.ID]++
			src.points = slices.Clone(r.points)
			sources = append(sources, src)
		}
		return false
	})
	return sources
}

func (a *Agent) releaseSources(sources []prefixSource, held *run) {
	for _, src := range sources {
		if src.run != held {
			a.releaseKeptRef(src.run.kept.ID)
		}
	}
}

// branch takes an idle session back to a stop the request follows. A
// waiting session may only be taken back on an exact resend of its input.
func (a *Agent) branch(group, grant, settings string, turn *apppb.BridgeTurn) *keptRun {
	request := bridgeconv.RequestDigest(turn)
	// A lost response from a side fork should restart that fork, never
	// take its parent back to the stop the side request branched from.
	discardedFork := false
	for a.bridgeRuns().Take(group, "branched", func(r *run, id string) bool {
		if r.kept != nil || len(r.conv.Pending()) == 0 || r.settings != settings || !r.conv.Resends(request) {
			return false
		}
		discardedFork = discardedFork || r.forkKeptID != ""
		return true
	}) {
	}
	if discardedFork {
		return nil
	}
	sources := a.sources(group, grant, settings, request, true)
	var held *run
	defer func() { a.releaseSources(sources, held) }()
	for _, src := range sources {
		var chosen *keptRun
		for _, pt := range slices.Backward(src.points) {
			conv := bridgeconv.Restore(pt.state)
			if _, ok := conv.Follows(turn); !ok {
				continue
			}
			data, ok := readTranscriptPrefix(src.path, pt)
			if !ok {
				continue
			}
			k := src.run.kept
			chosen = &keptRun{ID: k.ID, GrantID: k.GrantID, Group: k.Group, Settings: settings, Account: k.Account, Provider: k.Provider, Model: k.Model,
				State: pt.state, Used: time.Now(), Ready: true, origin: "taken_back", data: data}
			break
		}
		if chosen == nil && !src.waiting {
			continue
		}
		// It might have been continued or closed during the unlocked read.
		if a.bridgeRuns().Take(group, "branched", func(r *run, id string) bool {
			if r != src.run || r.served != src.served || r.settings != settings || src.waiting && !r.conv.Resends(request) {
				return false
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.kept[r.kept.ID] == r.kept && !r.kept.removed
		}) {
			if chosen != nil {
				held = src.run
				slog.Info("bridge run taken back", "run", src.id, "group", shortID(group))
			}
			return chosen
		}
		if chosen != nil {
			clear(chosen.data)
		}
	}
	return nil
}

// fork asks Claude Code to fork the nearest verified prefix. Stops
// waiting on calls require the normal history path for their results.
func (a *Agent) fork(group, grant, settings string, turn *apppb.BridgeTurn) *sideFork {
	sources := a.sources(group, grant, settings, "", false)
	var held *run
	defer func() { a.releaseSources(sources, held) }()
	for back := 0; back < maxPoints; back++ {
		for _, src := range sources {
			if back >= len(src.points) {
				continue
			}
			pt := src.points[len(src.points)-1-back]
			if pt.settings != settings || len(pt.state.Pending) > 0 {
				continue
			}
			conv := bridgeconv.Restore(pt.state)
			if in, ok := conv.Follows(turn); !ok || in.Answers != nil {
				continue
			}
			data, ok := readTranscriptPrefix(src.path, pt)
			if !ok {
				continue
			}
			if !a.bridgeRuns().Peek(group, func(r *run, id string, busy bool) bool {
				if r != src.run {
					return false
				}
				a.mu.Lock()
				defer a.mu.Unlock()
				return a.kept[r.kept.ID] == r.kept && !r.kept.removed && slices.ContainsFunc(r.points, func(current point) bool {
					return current.digest == pt.digest && current.size == pt.size && current.settings == pt.settings
				})
			}) {
				clear(data)
				continue
			}
			held = src.run
			slog.Info("bridge run forked", "run", src.id, "group", shortID(group), "points_back", back)
			return &sideFork{keptID: held.kept.ID, work: src.work, project: src.project, state: pt.state, data: data}
		}
	}
	return nil
}

func (r *run) forkSeed() string {
	return filepath.Join(r.project, r.claude+".seed.jsonl")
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
		_ = os.Remove(r.forkSeed())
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
