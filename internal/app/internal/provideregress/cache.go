package provideregress

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

const maxCache = 4 << 20

type Demand struct {
	Pinned   bool
	LastUsed time.Time
	Interval time.Duration
	Dialect  string
}

func (demand Demand) active(now time.Time) bool {
	return demand.Pinned || !demand.LastUsed.After(now) && now.Sub(demand.LastUsed) < time.Hour
}

type candidate struct {
	attempted     time.Time
	raw           json.RawMessage
	next, updated time.Time
	stale         bool
}

type schedule struct {
	process *Process
	entry   Entry
	demand  Demand
	status  candidate
	models  map[string]*candidate
	running bool
	changed time.Time
}

type Cache struct {
	mu      sync.Mutex
	entries map[string]*schedule
	queue   []string
	size    int
}

func (cache *Cache) invalidate(host *Host, entry string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for id, work := range cache.entries {
		if work.process.host != host || entry != "" && id != entry {
			continue
		}
		for _, model := range work.models {
			cache.size -= len(model.raw)
		}
		delete(cache.entries, id)
	}
	cache.queue = slices.DeleteFunc(cache.queue, func(id string) bool { return cache.entries[id] == nil })
}

func (cache *Cache) enqueue(id string) bool {
	if slices.Contains(cache.queue, id) {
		return true
	}
	if len(cache.queue) >= 128 {
		return false
	}
	cache.queue = append(cache.queue, id)
	return true
}

func (process *Process) Schedule(entry Entry, demand Demand, now time.Time) error {
	if demand.Interval == 0 {
		demand.Interval = 120 * time.Second
	}
	if !entryID.MatchString(entry.ID) || entry.Revision == 0 || demand.Interval < 30*time.Second || demand.Interval > 15*time.Minute || !atom.MatchString(demand.Dialect) || len(entry.Templates) > 8 {
		return ErrDenied
	}
	cache := process.host.cache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries == nil {
		cache.entries = map[string]*schedule{}
	}
	work := cache.entries[entry.ID]
	if work == nil || work.entry.Revision != entry.Revision || work.process != process {
		entry.Templates = slices.Clone(entry.Templates)
		ids := map[string]bool{}
		for index, template := range entry.Templates {
			if _, err := entry.Destination.Digest(template); err != nil || ids[template.ID] {
				return ErrDenied
			}
			ids[template.ID] = true
			entry.Templates[index].Project = slices.Clone(template.Project)
			entry.Templates[index].Query = slices.Clone(template.Query)
		}
		if work == nil && len(cache.entries) >= 128 {
			return ErrLimited
		}
		if work != nil {
			if work.entry.Revision > entry.Revision {
				return ErrDenied
			}
			for _, model := range work.models {
				cache.size -= len(model.raw)
			}
		}
		work = &schedule{process: process, entry: entry, models: map[string]*candidate{}}
		cache.entries[entry.ID] = work
	}
	work.demand = demand
	if !demand.active(now) {
		return nil
	}
	if work.models[demand.Dialect] == nil {
		if len(work.models) >= 32 {
			return ErrLimited
		}
		work.models[demand.Dialect] = new(candidate)
	}
	if _, due := work.due(now); !work.running && due && !cache.enqueue(entry.ID) {
		return ErrLimited
	}
	return nil
}

func (work *schedule) due(now time.Time) (string, bool) {
	if !work.demand.active(now) {
		return "", false
	}
	if !now.Before(work.status.next) {
		return "", true
	}
	for dialect, model := range work.models {
		if !now.Before(model.next) {
			return dialect, true
		}
	}
	return "", false
}

func (process *Process) changed(raw []byte) {
	var change struct {
		Entry string `json:"entry"`
		What  string `json:"what"`
	}
	if !strict(raw, &change, 1024) || (change.What != "models" && change.What != "status") {
		return
	}
	cache := process.host.cache
	cache.mu.Lock()
	work := cache.entries[change.Entry]
	cache.mu.Unlock()
	if work == nil || work.process != process {
		return
	}
	scope := process.scope(work.entry, change.What)
	if !process.host.policy.Access(scope, [32]byte{}).permits(scope) {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	now := time.Now()
	if cache.entries[change.Entry] != work || !work.demand.active(now) || now.Sub(work.changed) < time.Second {
		return
	}
	work.changed = now
	if change.What == "status" {
		work.status.next = now
	} else {
		for _, model := range work.models {
			model.next = model.attempted.Add(time.Hour)
		}
	}
	if _, due := work.due(now); !work.running && due {
		cache.enqueue(change.Entry)
	}
}

func (cache *Cache) Refresh(ctx context.Context, budget time.Duration) (bool, error) {
	cache.mu.Lock()
	if len(cache.queue) == 0 {
		now := time.Now()
		for id, work := range cache.entries {
			if _, due := work.due(now); !work.running && due {
				cache.enqueue(id)
			}
		}
	}
	if len(cache.queue) == 0 {
		cache.mu.Unlock()
		return false, nil
	}
	id := cache.queue[0]
	cache.queue = cache.queue[1:]
	work := cache.entries[id]
	dialect, due := work.due(time.Now())
	if !due || work.running {
		cache.mu.Unlock()
		return true, nil
	}
	work.running = true
	cache.mu.Unlock()
	reply, err := work.process.refresh(ctx, work.entry, dialect, budget)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries[id] != work {
		return true, ErrDenied
	}
	now := time.Now()
	work.running = false
	if dialect == "" {
		work.recordStatus(reply, now)
	} else {
		model := work.models[dialect]
		model.attempted = now
		model.next = now.Add(time.Hour)
		model.stale = err != nil
		if err == nil {
			list, _ := DecodeModels(reply.raw)
			model.next = now.Add(max(time.Hour, time.Duration(list.Fresh)*time.Millisecond))
			cache.store(model, reply.raw, now)
		}
	}
	if _, due := work.due(now); due {
		cache.enqueue(id)
	}
	return true, err
}

func (work *schedule) recordStatus(reply candidate, now time.Time) {
	// Reset timestamps are relative to validation, scheduling is relative to completion.
	work.status = reply
	work.status.next = now.Add(work.demand.Interval)
}

func (cache *Cache) store(model *candidate, raw []byte, now time.Time) {
	cache.size -= len(model.raw)
	model.raw = nil
	for cache.size+len(raw) > maxCache {
		var oldest *candidate
		for _, work := range cache.entries {
			for _, other := range work.models {
				if other.raw != nil && (oldest == nil || other.updated.Before(oldest.updated)) {
					oldest = other
				}
			}
		}
		cache.size -= len(oldest.raw)
		oldest.raw = nil
	}
	model.raw = raw
	model.updated = now
	cache.size += len(raw)
}

func (cache *Cache) Status(id string, now time.Time) Status {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if work := cache.entries[id]; work != nil {
		status, err := DecodeStatus(work.status.raw, work.status.updated)
		if err == nil && now.Sub(time.UnixMilli(*status.Observed)) < 10*time.Minute {
			return status
		}
	}
	return Status{Health: "unknown"}
}

func (cache *Cache) Models(id, dialect string, now time.Time) (Models, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if work := cache.entries[id]; work != nil {
		if model := work.models[dialect]; model != nil && model.raw != nil {
			list, err := DecodeModels(model.raw)
			return list, err == nil && !model.stale && now.Before(model.updated.Add(time.Duration(list.Fresh)*time.Millisecond))
		}
	}
	return Models{}, false
}
