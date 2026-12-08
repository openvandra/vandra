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
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

// After a session's first message Claude Code adds what it tells the model
// of itself (its environment, its model, the date) and a note of where it
// put the message's images; a transcript written for a conversation adds
// them as Claude Code would have. What they say is Claude Code's alone to
// know: it is learned, once for each provider and model a run starts with,
// from a Claude Code started as runs are and given a first message while
// it can reach no model, which it writes before it asks.

// maxOpenings bounds the openings learned; primeWait bounds learning one.
const (
	maxOpenings = 64
	primeWait   = 30 * time.Second
)

// opening is what Claude Code adds after a session's first message:
// attachments, as it writes them, and where entries holds nil, its note of
// the message's images.
type opening struct {
	entries []json.RawMessage
	// note is the path of an image noted, its working folder, project
	// folder, session and file name as \x00W, \x00P, \x00S and \x00F.
	note string
}

// path is where Claude Code puts the n-th image session's user gave, of
// mediaType, working in work.
func (o *opening) path(work, session string, n int, mediaType string) string {
	ext := strings.TrimPrefix(mediaType, "image/")
	if ext == "jpeg" {
		ext = "jpg"
	}
	return strings.NewReplacer("\x00W", work, "\x00P", projectFolder(work), "\x00S", session, "\x00F", strconv.Itoa(n)+"."+ext).Replace(o.note)
}

// openingFor is the opening of runs started with p and model, learned
// under root once.
func (a *Agent) openingFor(ctx context.Context, p *app.Provider, model, root string) (*opening, error) {
	key := providerKey(p) + "\x00" + model
	a.mu.Lock()
	o := a.openings[key]
	a.mu.Unlock()
	if o != nil {
		return o, nil
	}
	o, err := a.prime(ctx, p, model, root)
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

// primeImage is the image the first message learning an opening carries.
var primeImage = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

// prime learns the opening of runs started with p and model, from a
// Claude Code started as they are, in a folder of its own under root,
// whose every connection is refused: it asks no model.
func (a *Agent) prime(ctx context.Context, p *app.Provider, model, root string) (*opening, error) {
	session := newID()
	work := filepath.Join(root, session)
	project := filepath.Join(a.Projects, projectFolder(work))
	dir, err := os.MkdirTemp(a.Engine, "vandra-prime-")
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
		for _, d := range []string{dir, work, project} {
			_ = os.RemoveAll(d)
		}
		a.mu.Lock()
		delete(a.engineSessions, session)
		if a.engineFolders[filepath.Base(project)]--; a.engineFolders[filepath.Base(project)] <= 0 {
			delete(a.engineFolders, filepath.Base(project))
		}
		a.mu.Unlock()
	}()
	for _, d := range []string{work, project} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	// A port nothing listens on.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	refused := "http://" + l.Addr().String()
	_ = l.Close()
	system := filepath.Join(dir, ".system")
	if err := os.WriteFile(system, nil, 0o600); err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	socket, err := a.socket("bridge/" + hex.EncodeToString(b))
	if err != nil {
		return nil, err
	}
	env, err := providerEnv(os.Environ(), p)
	if err != nil {
		return nil, err
	}
	unreached := map[string]string{"HTTPS_PROXY": refused, "HTTP_PROXY": refused, "NO_PROXY": "", "CLAUDE_CODE_MAX_RETRIES": "0"}
	if p != nil && p.BaseURL != "" {
		unreached["ANTHROPIC_BASE_URL"] = refused
	}
	env = append(append(settingsEnv(env), engineVars...), "CLAUDE_CODE_TMPDIR="+work)
	for k, v := range unreached {
		env = append(env, k+"="+v)
	}
	args := engineArgs(p, &apppb.BridgeTurn{}, model, system, false, session, false, unreached)
	proc, err := start(ctx, nil, socket, a.Command, args, env, work, nil, true)
	if err != nil {
		return nil, err
	}
	defer proc.kill()
	if err := proc.send(map[string]any{
		"type": "user", "uuid": newID(), "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "."},
			imageBlock(&apppb.BridgeImage{MediaType: "image/png", Data: primeImage}),
		}},
		"origin": map[string]any{"kind": "human"},
	}); err != nil {
		return nil, err
	}
	record := filepath.Join(project, session+".jsonl")
	wait, cancel := context.WithTimeout(ctx, primeWait)
	defer cancel()
	for {
		if o, done := readOpening(record, work, session); done {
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

// readOpening reads the opening session's record at path, working in work,
// holds once Claude Code is about to ask the model; done says it does.
func readOpening(path, work, session string) (o *opening, done bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entries []json.RawMessage
	note := ""
	opened := false
	lines := bufio.NewScanner(bytes.NewReader(b))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e struct {
			Type       string          `json:"type"`
			IsMeta     bool            `json:"isMeta"`
			Attachment json.RawMessage `json:"attachment"`
			Message    struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Type == "api-request-shape" || e.Type == "api-request" || e.Type == "assistant":
			if !opened || len(entries) == 0 {
				return nil, true
			}
			return &opening{entries: entries, note: note}, true
		case e.Type == "user" && !e.IsMeta:
			opened = true
		case !opened:
		case e.Type == "user" && len(e.Message.Content) != 0:
			text := strings.TrimSuffix(strings.TrimPrefix(e.Message.Content[0].Text, "[Image: source: "), "]")
			note = strings.NewReplacer(session, "\x00S", "1.png", "\x00F").Replace(text)
			note = strings.Replace(note, projectFolder(work), "\x00P", 1)
			note = strings.Replace(note, work, "\x00W", 1)
			entries = append(entries, nil)
		case e.Type == "attachment":
			var kind struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(e.Attachment, &kind) == nil && kind.Type != "prompt_snapshot" {
				entries = append(entries, e.Attachment)
			}
		}
	}
	return nil, false
}
