package acpagent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
)

// maxLoading bounds the sessions loaded at once to fill their transcripts.
const maxLoading = 2

// loads are the sessions being loaded to fill their transcripts.
type loads struct {
	mu sync.Mutex
	m  map[string]bool
}

func (l *loads) start(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m[id] || len(l.m) >= maxLoading {
		return false
	}
	l.m[id] = true
	return true
}

func (l *loads) end(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, id)
}

// fill loads a session the agent ran outside Vandra, writing what it
// replays as its transcript, if it has none and the agent loads sessions.
// It runs on its own: the transcript appears once loaded.
func (a *Agent) fill(s app.SessionRef, path string) {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return
	}
	p := a.cur.Load()
	if p == nil || !p.init.AgentCapabilities.LoadSession || p.open.get(s.Native) != nil || a.sinks.get(s.Native) != nil {
		return
	}
	if !a.loading.start(s.Native) {
		return
	}
	go func() {
		defer a.loading.end(s.Native)
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		if setup, err := a.load(ctx, p, s.Native, s.Cwd, nil, nil); err == nil {
			a.opened(p, s.Native, setup, false)
		}
	}()
}

// load loads a session, writing its replay as its transcript where it has
// none yet, and leaving one it has as it is. held is the sink that holds
// the session, a turn's, given it back once loaded; nil, the load holds
// it alone.
func (a *Agent) load(ctx context.Context, p *proc, native, cwd string, held sink, external []app.MCPServer, tools ...app.Tool) (acp.SessionSetup, error) {
	path := a.transcriptPath(native)
	w := io.Discard
	var tmp *os.File
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		f, err := os.CreateTemp(filepath.Dir(path), ".load-*")
		if err != nil {
			return acp.SessionSetup{}, err
		}
		tmp, w = f, f
		defer func() {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}()
	}
	rec := newRecorder(a, w, nil)
	if held == nil {
		if err := a.sinks.claim(native, rec); err != nil {
			return acp.SessionSetup{}, err
		}
	} else {
		a.sinks.swap(native, held, rec)
	}
	// The sink is given back however the load ends; the session is open
	// here only once the agent answers it loaded.
	var once sync.Once
	giveBack := func() {
		once.Do(func() {
			if held == nil {
				a.sinks.drop(native, rec)
			} else {
				a.sinks.swap(native, rec, held)
			}
		})
	}
	defer giveBack()
	// What comes once the replay is answered is not the replay: the
	// session is open here and its sink given back before it is handled,
	// so that a turn the agent goes on with by itself is stopped.
	answered := func() {
		p.closeLater(p.open.reserve(native))
		giveBack()
	}
	m, err := a.newSessionMCP(tools)
	if err != nil {
		return acp.SessionSetup{}, err
	}
	keep := false
	defer func() {
		if !keep {
			m.close()
		}
	}()
	server, err := m.config()
	if err != nil {
		return acp.SessionSetup{}, err
	}
	servers, err := buildMCPServers(server, external, p.init.AgentCapabilities.McpCapabilities)
	if err != nil {
		return acp.SessionSetup{}, err
	}
	setup, err := p.p.LoadSession(ctx, native, cwd, answered, servers...)
	if err == nil {
		p.open.setMCP(native, m, app.MCPServersKey(external))
		keep = true
	}
	if err != nil {
		return setup, err
	}
	if err := rec.finish(); err != nil {
		return setup, err
	}
	if tmp != nil {
		// Linked rather than renamed, so a transcript written meanwhile
		// is never replaced.
		if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return setup, err
		}
	}
	return setup, nil
}
