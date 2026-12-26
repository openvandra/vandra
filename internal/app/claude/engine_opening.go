package claude

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// After a session's first message Claude Code adds what it tells the model
// of itself: its environment, model and date. Learn those attachments from
// a Claude Code that writes its opening before it can reach any model.

// maxOpenings bounds the openings learned; primeWait bounds learning one.
const (
	maxOpenings = 64
	primeWait   = 30 * time.Second
)

// opening is what Claude Code adds after a session's first message.
type opening struct {
	entries []json.RawMessage
	model   string
}

// openingFor learns the opening for these run settings under root once.
// Tools affect the opening too: offering Agent adds agent types.
func (a *Agent) openingFor(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, root string) (*opening, error) {
	key := providerKey(p) + "\x00" + model + "\x00" + bridgeconv.Settings(turn)
	a.mu.Lock()
	o := a.openings[key]
	a.mu.Unlock()
	if o != nil {
		return o, nil
	}
	o, err := a.prime(ctx, p, turn, model, root)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.openings == nil || len(a.openings) >= maxOpenings {
		a.openings = map[string]*opening{}
	}
	a.openings[key] = o
	return o, nil
}

// prime learns the opening of runs started with these settings, from a
// Claude Code started as they are, in a folder of its own under root,
// whose every connection is refused: it asks no model.
func (a *Agent) prime(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, root string) (*opening, error) {
	session := newID()
	work := filepath.Join(root, "work", session)
	project := filepath.Join(a.Projects, projectFolder(work))
	dir, err := os.MkdirTemp(root, "vandra-prime-")
	if err != nil {
		return nil, err
	}
	// The engine's, not the user's, while it lasts.
	a.mu.Lock()
	if a.engineFolders == nil {
		a.engineFolders, a.engineSessions = map[string]int{}, map[string]bool{}
	}
	a.engineFolders[filepath.Base(project)]++
	a.engineSessions[session] = true
	a.mu.Unlock()
	defer func() {
		for _, d := range []string{dir, work} {
			_ = os.RemoveAll(d)
		}
		a.mu.Lock()
		delete(a.engineSessions, session)
		if a.engineFolders[filepath.Base(project)]--; a.engineFolders[filepath.Base(project)] <= 0 {
			delete(a.engineFolders, filepath.Base(project))
		}
		a.mu.Unlock()
	}()
	physical := filepath.Join(dir, "project")
	for _, d := range []string{work, physical, a.Projects} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.Symlink(physical, project); err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(project) }()
	// A port nothing listens on.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	refused := "http://" + l.Addr().String()
	_ = l.Close()
	system := filepath.Join(dir, ".system")
	body, appended := engineSystem(turn.GetSystem())
	if err := os.WriteFile(system, []byte(body), 0o600); err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	socket, err := a.socket("bridge/" + hex.EncodeToString(b))
	if err != nil {
		return nil, err
	}
	env, err := providerEnv(settingsEnv(os.Environ()), p)
	if err != nil {
		return nil, err
	}
	unreached := map[string]string{"HTTPS_PROXY": refused, "HTTP_PROXY": refused, "NO_PROXY": "", "CLAUDE_CODE_MAX_RETRIES": "0"}
	if p != nil && p.BaseURL != "" {
		unreached["ANTHROPIC_BASE_URL"] = refused
	}
	env = engineEnv(env, work)
	for k, v := range unreached {
		env = append(env, k+"="+v)
	}
	args := engineArgs(p, turn, model, system, appended, session, false, "", unreached)
	r := &run{}
	r.offers(turn)
	proc, err := start(ctx, nil, socket, a.Command, args, env, work, r.offered, true)
	if err != nil {
		return nil, err
	}
	defer proc.kill()
	if err := proc.send(map[string]any{
		"type": "user", "uuid": newID(), "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "."},
		}},
		"origin": map[string]any{"kind": "human"},
	}); err != nil {
		return nil, err
	}
	record := filepath.Join(project, session+".jsonl")
	wait, cancel := context.WithTimeout(ctx, primeWait)
	defer cancel()
	for {
		if o, done := readOpening(record); done {
			if o == nil {
				return nil, errors.New("claude: no opening written")
			}
			return o, nil
		}
		select {
		case <-wait.Done():
			return nil, errors.New("claude: no opening written in time")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// readOpening reads the opening attachments at path; done says Claude
// Code has written them and is about to ask the model.
func readOpening(path string) (o *opening, done bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entries []json.RawMessage
	var model string
	opened := false
	lines := bufio.NewScanner(bytes.NewReader(b))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e struct {
			Type       string          `json:"type"`
			IsMeta     bool            `json:"isMeta"`
			Attachment json.RawMessage `json:"attachment"`
		}
		if json.Unmarshal(lines.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Type == "api-request-shape" || e.Type == "api-request" || e.Type == "assistant":
			if !opened || len(entries) == 0 {
				return nil, true
			}
			return &opening{entries: entries, model: model}, true
		case e.Type == "user" && !e.IsMeta:
			opened = true
		case !opened:
		case e.Type == "attachment":
			var kind struct {
				Type     string `json:"type"`
				Identity struct {
					ModelID string `json:"modelId"`
				} `json:"identity"`
			}
			if json.Unmarshal(e.Attachment, &kind) == nil && kind.Type != "prompt_snapshot" {
				entries = append(entries, e.Attachment)
				if kind.Type == "model" {
					model = kind.Identity.ModelID
				}
			}
		}
	}
	return nil, false
}
