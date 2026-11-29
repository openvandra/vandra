package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/agentops"
)

// operationLogPrefix names the logs of what operations' installers print:
// "agent-operations/<id>".
const operationLogPrefix = "agent-operations/"

// operationLogs holds, in memory, the output of the operations kept: at
// most agentops.MaxOutput each, in entries of at most agentops.Chunk, the
// oldest dropped first.
type operationLogs struct {
	changed func(log string)
	mu      sync.Mutex
	logs    map[string]*operationLog
}

type operationLog struct {
	logs    *operationLogs
	name    string
	epoch   [16]byte
	start   uint64
	entries [][]byte
	bytes   int
	// refused says the installer was refused a write for permissions.
	refused bool
}

func newOperationLogs(changed func(string)) *operationLogs {
	return &operationLogs{changed: changed, logs: map[string]*operationLog{}}
}

// open starts operation id's log anew.
func (ls *operationLogs) open(id string) *operationLog {
	l := &operationLog{logs: ls, name: operationLogPrefix + id}
	_, _ = rand.Read(l.epoch[:])
	ls.mu.Lock()
	ls.logs[id] = l
	ls.mu.Unlock()
	return l
}

// keep drops the logs of operations not in ids.
func (ls *operationLogs) keep(ids []string) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for id := range ls.logs {
		if !slices.Contains(ids, id) {
			delete(ls.logs, id)
		}
	}
}

// Write appends p, in chunks, and never blocks the installer.
func (l *operationLog) Write(p []byte) (int, error) {
	n := len(p)
	ls := l.logs
	ls.mu.Lock()
	if bytes.Contains(p, []byte("EACCES")) || bytes.Contains(bytes.ToLower(p), []byte("permission denied")) {
		l.refused = true
	}
	for len(p) > 0 {
		k := min(len(p), agentops.Chunk)
		l.entries = append(l.entries, bytes.Clone(p[:k]))
		l.bytes += k
		p = p[k:]
	}
	for l.bytes > agentops.MaxOutput {
		l.bytes -= len(l.entries[0])
		l.entries = l.entries[1:]
		l.start++
	}
	ls.mu.Unlock()
	if ls.changed != nil {
		ls.changed(l.name)
	}
	return n, nil
}

// denied says the installer said it was refused a write.
func (l *operationLog) denied() bool {
	l.logs.mu.Lock()
	defer l.logs.mu.Unlock()
	return l.refused
}

func (ls *operationLogs) ReadLog(_ context.Context, _ keywire.Peer, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	id, ok := strings.CutPrefix(name, operationLogPrefix)
	if !ok {
		return state.LogPage{}, &state.Rejection{Code: "not_found", Message: "no such log"}
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	l := ls.logs[id]
	if l == nil {
		return state.LogPage{}, &state.Rejection{Code: "not_found", Message: "no output of operation " + id}
	}
	page := state.LogPage{Epoch: l.epoch, Start: l.start, Head: l.start + uint64(len(l.entries))}
	size := 0
	for i := from; i >= l.start && i < page.Head && len(page.Entries) < limit; i++ {
		e := l.entries[i-l.start]
		if len(page.Entries) > 0 && size+len(e) > maxBytes {
			break
		}
		page.Entries = append(page.Entries, e)
		size += len(e)
	}
	return page, nil
}

// operationLogSource serves the operations' logs of the App's manager.
type operationLogSource struct{ a *App }

func (s operationLogSource) ReadLog(ctx context.Context, peer keywire.Peer, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	if s.a.mgr == nil {
		return state.LogPage{}, &state.Rejection{Code: "not_found", Message: "no such log"}
	}
	return s.a.mgr.logs.ReadLog(ctx, peer, name, from, limit, maxBytes)
}
