package claude

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// After a session's first message Claude Code adds what it tells the model
// of itself: its environment, model and date. Learn those attachments from
// a Claude Code that writes its opening before it can reach any model.

// maxOpenings bounds the number of cached openings.
const maxOpenings = 64

// primeWait includes process initialization. A variable for tests.
var primeWait = 30 * time.Second

// opening is what Claude Code adds after a session's first message.
type opening struct {
	entries  []json.RawMessage
	model    string
	snapshot map[string]any
}

// Each caller owns only its wait. The last one to leave cancels the
// process, which the Agent tracks through cleanup even after a new probe
// for the same key starts.
type openingFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	opening *opening
	err     error
}

func (a *Agent) openingFor(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, root string) (*opening, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := providerKey(p) + "\x00" + model + "\x00" + bridgeconv.Settings(turn)
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return nil, context.Canceled
	}
	if o := a.openings[key]; o != nil {
		a.mu.Unlock()
		return o, nil
	}
	f := a.openingFlights[key]
	if f == nil {
		if a.openingFlights == nil {
			a.openingFlights = make(map[string]*openingFlight)
		}
		probe, cancel := context.WithTimeout(context.Background(), primeWait)
		f = &openingFlight{done: make(chan struct{}), cancel: cancel}
		a.openingFlights[key] = f
		// The initiator can return while the child still needs these settings.
		// Keep no caller history, checkpoint, seal key or login material.
		settings := proto.CloneOf(&apppb.BridgeTurn{Model: turn.GetModel(), System: turn.GetSystem(), Effort: turn.GetEffort(), Tools: turn.GetTools()})
		if p != nil {
			p = &app.Provider{Kind: p.Kind, Bridged: p.Bridged}
		}
		a.openingWG.Go(func() {
			defer cancel()
			o, err := a.prime(probe, p, settings, model, root)
			a.finishOpening(probe, key, f, o, err)
		})
	}
	f.waiters++
	a.mu.Unlock()

	select {
	case <-ctx.Done():
		a.mu.Lock()
		f.waiters--
		if f.waiters == 0 && a.openingFlights[key] == f {
			delete(a.openingFlights, key)
			f.cancel()
		}
		a.mu.Unlock()
		return nil, ctx.Err()
	case <-f.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return f.opening, f.err
	}
}

// Publish only a completed opening. An abandoned probe may already have
// been replaced by a new probe for this key.
func (a *Agent) finishOpening(ctx context.Context, key string, f *openingFlight, o *opening, err error) {
	a.mu.Lock()
	if a.openingFlights[key] == f {
		delete(a.openingFlights, key)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		if a.openings == nil || len(a.openings) >= maxOpenings {
			a.openings = map[string]*opening{}
		}
		a.openings[key], f.opening = o, o
	}
	a.mu.Unlock()
	if err != nil {
		f.err = openingFailure(err)
	}
	close(f.done)
}

// Neither the child's output nor a filesystem error is safe to log.
func openingFailure(err error) error {
	reason := "probe_start"
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		reason = "probe_timeout"
	case errors.Is(err, errExited):
		reason = "probe_exit"
	case errors.Is(err, errProbeInvalid):
		reason = "probe_invalid"
	case errors.Is(err, errProbePrivate):
		reason = "probe_private"
	}
	slog.Warn("bridge opening failed", "reason", reason)
	return &bridgeconv.Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Msg: "Claude Code could not establish a private environment"}
}

var (
	errProbeInvalid = errors.New("probe_invalid")
	errProbePrivate = errors.New("probe_private")
)

// The disconnected child has its own empty config and a dummy key. Only
// the real run gets the user's login and network for refresh or sign-in
// errors. Keep the same model selection without invoking a key helper.
func probeEnv(p *app.Provider, config, work, refused string) ([]string, map[string]string) {
	env := slices.DeleteFunc(childEnv(settingsEnv(os.Environ())), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if slices.Contains(modelVars, key) {
			return p != nil && (p.Bridged || p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT)
		}
		return settingsKeys[key] || key == "CLAUDE_CONFIG_DIR" || key == "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR"
	})
	if p != nil && p.Bridged {
		env = append(env, pickedVars...)
	}
	env = append(env, "CLAUDE_CONFIG_DIR="+config, "ANTHROPIC_API_KEY=unused")
	blocked := map[string]string{
		"ANTHROPIC_BASE_URL": refused, "ANTHROPIC_VERTEX_BASE_URL": refused, "ANTHROPIC_FOUNDRY_BASE_URL": refused,
		"HTTPS_PROXY": refused, "HTTP_PROXY": refused, "ALL_PROXY": refused, "NO_PROXY": "",
		"https_proxy": refused, "http_proxy": refused, "all_proxy": refused, "no_proxy": "",
		"CLAUDE_CODE_MAX_RETRIES": "0",
	}
	for k, v := range blocked {
		env = append(env, k+"="+v)
	}
	return engineEnv(env, work), blocked
}

// prime learns the opening of runs started with these settings, from a
// Claude Code started as they are, in a folder of its own under root,
// whose every connection is refused: it asks no model.
func (a *Agent) prime(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn, model, root string) (*opening, error) {
	session := newID()
	work := filepath.Join(root, "work", session)
	// Release can remove an empty root. Hold its lock until we have a child.
	a.mu.Lock()
	_, err := engineRoot(root)
	var dir string
	if err == nil {
		dir, err = os.MkdirTemp(root, "vandra-prime-")
	}
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	defer func() { _ = os.RemoveAll(work) }()
	config := filepath.Join(dir, "config")
	project := filepath.Join(config, "projects", projectFolder(work))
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
	env, blocked := probeEnv(p, config, work, refused)
	args := engineArgs(nil, turn, model, system, appended, session, false, "", blocked)
	r := &run{}
	r.offers(turn)
	h, finish, err := agentprocess.HoldTemporary(ctx, agentprocess.Spec{
		DiscardStderr: true, Socket: socket, Name: a.Command, Args: args, Env: append(env, "PWD="+work),
		Dir: work, WriteTimeout: writeTimeout, MaxOutput: heldOutput,
	})
	if err != nil {
		return nil, err
	}
	defer finish()
	proc, err := initializeProcess(ctx, h, r.offered, true)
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
		return nil, errExited
	}
	record := filepath.Join(project, session+".jsonl")
	exited := false
	for {
		if o, done := readOpening(record); done {
			if o == nil {
				return nil, errProbeInvalid
			}
			if o.namesDirectory(root) {
				return nil, errProbePrivate
			}
			return o, nil
		}
		if exited {
			return nil, errExited
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-proc.done:
			// Read once more in case the child flushed its last line on exit.
			exited = true
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// The working directory and private config are both beneath root. Check
// decoded strings, including escaped paths, before reusing any attachment.
func (o *opening) namesDirectory(root string) bool {
	for _, entry := range o.entries {
		d := json.NewDecoder(bytes.NewReader(entry))
		d.UseNumber()
		for {
			token, err := d.Token()
			if err != nil {
				break
			}
			if s, ok := token.(string); ok && (strings.Contains(s, root) || strings.Contains(s, filepath.ToSlash(root))) {
				return true
			}
		}
	}
	return false
}

// readOpening reads the opening attachments at path; done says Claude
// Code has written them and is about to ask the model.
func readOpening(path string) (o *opening, done bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var learned opening
	opened := false
	defer clear(b)
	for line := range bytes.Lines(b) {
		var e struct {
			Type       string          `json:"type"`
			IsMeta     bool            `json:"isMeta"`
			Attachment json.RawMessage `json:"attachment"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.Type == "api-request-shape" || e.Type == "api-request" || e.Type == "assistant":
			if learned.snapshot == nil {
				return nil, true
			}
			return &learned, true
		case e.Type == "user" && !e.IsMeta:
			opened = true
		case !opened:
		case e.Type == "attachment":
			var kind struct {
				Type     string         `json:"type"`
				Snapshot map[string]any `json:"snapshot"`
				Identity struct {
					ModelID string `json:"modelId"`
				} `json:"identity"`
			}
			if json.Unmarshal(e.Attachment, &kind) != nil {
				continue
			}
			switch kind.Type {
			case "environment":
				if learned.snapshot != nil || !validEngineSnapshot(kind.Snapshot) {
					return nil, true
				}
				learned.snapshot = kind.Snapshot
				continue
			case "prompt_snapshot":
				continue
			case "model":
				learned.model = kind.Identity.ModelID
			}
			learned.entries = append(learned.entries, e.Attachment)
		}
	}
	return nil, false
}
