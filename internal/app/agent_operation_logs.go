package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/app/internal/netroute"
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
	// logins are the proxy logins the installer was given, taken out of
	// what it prints, with any URL's login, a line at a time: partial is
	// the line it is printing, held until it ends, Chunk at most. A longer
	// line is left out to its end, skipping meanwhile, as it cannot be
	// taken out of piece by piece.
	logins   []string
	partial  []byte
	skipping bool
	// refused says the installer was refused a write for permissions.
	refused bool
}

func newOperationLogs(changed func(string)) *operationLogs {
	return &operationLogs{changed: changed, logs: map[string]*operationLog{}}
}

// open starts operation id's log anew, for an installer given logins.
func (ls *operationLogs) open(id string, logins []string) *operationLog {
	l := &operationLog{logs: ls, name: operationLogPrefix + id, logins: logins}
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

// Write appends the lines p ends, in chunks, and never blocks the
// installer. The output an installer prints is read by every device of
// the Network, so a proxy login it prints is taken out first.
func (l *operationLog) Write(p []byte) (int, error) {
	n := len(p)
	ls := l.logs
	ls.mu.Lock()
	if l.skipping {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			ls.mu.Unlock()
			return n, nil
		}
		p, l.skipping = p[i+1:], false
	}
	l.partial = append(l.partial, p...)
	end := bytes.LastIndexByte(l.partial, '\n') + 1
	lines := bytes.Clone(l.partial[:end])
	l.partial = bytes.Clone(l.partial[end:])
	if len(l.partial) > agentops.Chunk {
		lines = append(lines, longLine...)
		l.partial, l.skipping = nil, true
	}
	l.append(lines)
	ls.mu.Unlock()
	if ls.changed != nil && len(lines) > 0 {
		ls.changed(l.name)
	}
	return n, nil
}

// longLine stands in the log for a line too long to keep.
var longLine = fmt.Appendf(nil, "Vandra: a line of over %d KiB is left out\n", agentops.Chunk>>10)

// end appends the line the installer left unfinished.
func (l *operationLog) end() {
	ls := l.logs
	ls.mu.Lock()
	rest := l.partial
	l.partial = nil
	l.append(rest)
	ls.mu.Unlock()
	if ls.changed != nil && len(rest) > 0 {
		ls.changed(l.name)
	}
}

// append adds p, whole lines, without logins. l.logs.mu is held.
func (l *operationLog) append(p []byte) {
	if len(p) == 0 {
		return
	}
	p = []byte(netroute.Redact(string(p), l.logins...))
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
}

// saidLines and saidBytes bound what tail says of an installer's output.
const (
	saidLines = 3
	saidBytes = 400
)

// tail is the last lines the installer printed with something on them,
// joined, for a failure's message.
func (l *operationLog) tail() string {
	l.logs.mu.Lock()
	var buf []byte
	for i := len(l.entries) - 1; i >= 0 && len(buf) < 4*saidBytes; i-- {
		buf = append(bytes.Clone(l.entries[i]), buf...)
	}
	l.logs.mu.Unlock()
	var keep []string
	lines := strings.Split(string(bytes.ToValidUTF8(buf, nil)), "\n")
	for i := len(lines) - 1; i >= 0 && len(keep) < saidLines; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" && !strings.HasPrefix(line, "Vandra: ") {
			keep = append([]string{line}, keep...)
		}
	}
	s := strings.Join(keep, " · ")
	if len(s) > saidBytes {
		s = "…" + strings.ToValidUTF8(s[len(s)-saidBytes:], "")
	}
	return s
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
