//go:build !windows

package acpagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

const (
	// leftoverTimeout bounds ending a holder an earlier Node left on our socket.
	leftoverTimeout = 30 * time.Second
	// forceAfter is how long a holder has to end its agent once told to.
	forceAfter = 3 * time.Second
)

type holdsState struct {
	holdsMu  sync.Mutex
	holdsDir string

	active   map[string]keptTurn
	detached map[string]*detachedTurn
}

// heldTag is the bounded state left with the holder for the next plugin.
type heldTag struct {
	Account string                 `json:"account,omitempty"`
	Init    acp.InitializeResponse `json:"init"`
	NextID  int64                  `json:"nextId,omitempty"`
	Open    map[string]keptSession `json:"open,omitempty"`
	Turns   map[string]keptTurn    `json:"turns,omitempty"`
}

func (a *Agent) heldBusyLocked() bool {
	return len(a.held.active) > 0 || len(a.held.detached) > 0
}

func (a *Agent) heldBusyNativeLocked(native string) bool {
	for _, kt := range a.held.active {
		if kt.Native == native {
			return true
		}
	}
	for _, dt := range a.held.detached {
		if dt.kept.Native == native {
			return true
		}
	}
	return false
}

// holdSockets returns the main holder socket and its equal-length companion
// read-only inspect socket ("q" + 15 hex chars, never longer than main and
// disjoint from 16-hex main sockets and "m"-prefixed MCP sockets).
func holdSockets(holdsDir, key string) (mainSock, inspectSock string) {
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:8])
	return filepath.Join(holdsDir, name), filepath.Join(holdsDir, "q"+name[:15])
}

// CheckHeldSessionIdle verifies via a non-disruptive read-only query that no
// leftover holder on (holdsDir, holdKey, accountID) is running or holding open
// native. Fails closed whenever the holder state cannot be cleanly confirmed.
func CheckHeldSessionIdle(ctx context.Context, holdsDir, holdKey, accountID, native string) error {
	if holdsDir == "" || holdKey == "" || native == "" {
		return nil
	}
	socket, inspectSock := holdSockets(holdsDir, holdKey)
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := agentprocess.Inspect(pctx, socket, inspectSock)
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("acpagent: cannot confirm held session is idle: %w", err)
	}
	if info.Exited {
		return nil
	}
	if info.Attached {
		return errors.New("acpagent: session holder is in use by another process")
	}
	var tag heldTag
	if err := json.Unmarshal(info.Tag, &tag); err != nil {
		return errors.New("acpagent: cannot read held session state")
	}
	if tag.Account != accountID {
		return errors.New("acpagent: held process belongs to another account")
	}
	_, sentPrompts, _ := sentBefore(info.InputLog)
	for _, kt := range tag.Turns {
		if kt.Native != native || kt.PromptID <= 0 {
			continue
		}
		if !info.Lost && sentPrompts[kt.PromptID].SessionID != kt.Native {
			continue
		}
		return errors.New("acpagent: the session is busy")
	}
	if _, open := tag.Open[native]; open {
		return errors.New("acpagent: a leftover process still holds this session open")
	}
	return nil
}

func heldTagActive(rawTag, inputLog []byte, lost bool, accountID string) (sameAccount, active bool) {
	var tag heldTag
	if json.Unmarshal(rawTag, &tag) != nil || tag.Account != accountID {
		return false, false
	}
	_, sentPrompts, _ := sentBefore(inputLog)
	for _, kt := range tag.Turns {
		if kt.Native == "" || kt.PromptID <= 0 {
			continue
		}
		if !lost && sentPrompts[kt.PromptID].SessionID != kt.Native {
			continue
		}
		return true, true
	}
	return true, false
}

// HasHeldTurn probes the holder socket for (holdsDir, holdKey, accountID)
// without disrupting it, reporting whether an earlier Node left an unclaimed
// running turn (or an uninspectable/unrecognized live holder) on that account.
func HasHeldTurn(ctx context.Context, holdsDir, holdKey, accountID string) bool {
	if holdsDir == "" || holdKey == "" {
		return false
	}
	socket, inspectSock := holdSockets(holdsDir, holdKey)
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// A turn that just ended may not have reached the holder's tag yet, and an
	// inspection does not queue behind it, so look again before calling it busy.
	settled := time.After(500 * time.Millisecond)
	for {
		info, err := agentprocess.Inspect(pctx, socket, inspectSock)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return false
		}
		if err != nil {
			// Fail closed if the socket exists and could not be cleanly probed.
			return true
		}
		if info.Exited {
			return false
		}
		same, active := heldTagActive(info.Tag, info.InputLog, info.Lost, accountID)
		if !same {
			return true
		}
		if !active {
			return false
		}
		select {
		case <-settled:
			return true
		case <-pctx.Done():
			return true
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// RetireIdleHeld stops an idle held process belonging to accountID on
// (holdsDir, holdKey) so another plugin generation cannot reuse an ACP process
// started under previous credentials. It fails closed without calling Attach
// whenever the holder cannot be inspected, identified, or confirmed idle, and
// returns an error if process exit cannot be confirmed.
func RetireIdleHeld(ctx context.Context, holdsDir, holdKey, accountID string) error {
	if holdsDir == "" || holdKey == "" {
		return nil
	}
	socket, inspectSock := holdSockets(holdsDir, holdKey)
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := agentprocess.Inspect(pctx, socket, inspectSock)
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("acpagent: cannot inspect held process: %w", err)
	}
	if info.Exited {
		return nil
	}
	same, active := heldTagActive(info.Tag, info.InputLog, info.Lost, accountID)
	if !same {
		return errors.New("acpagent: cannot confirm held process identity")
	}
	if active {
		return errors.New("acpagent: held process has an active turn")
	}
	actx, acancel := context.WithTimeout(ctx, 5*time.Second)
	defer acancel()
	h, err := agentprocess.Attach(actx, socket)
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("acpagent: cannot attach to idle held process: %w", err)
	}
	if same, active := heldTagActive(h.Tag, h.Input, h.Lost, accountID); !same || active {
		h.Release()
		return errors.New("acpagent: held process is busy or unrecognized")
	}
	ectx, ecancel := context.WithTimeout(ctx, leftoverTimeout)
	defer ecancel()
	if !retireHeld(ectx, h) {
		return errors.New("acpagent: could not confirm idle held process exited")
	}
	return nil
}

type keptSession struct {
	Mode          string            `json:"mode,omitempty"`
	Fallback      map[string]string `json:"fallback,omitempty"`
	Requested     string            `json:"requested,omitempty"`
	Config        map[string]string `json:"config,omitempty"`
	NamedModels   bool              `json:"namedModels,omitempty"`
	PendingModels []string          `json:"pendingModels"` // [] still needs validation, null does not
	Categories    map[string]string `json:"categories,omitempty"`
	MCPSocket     string            `json:"mcpSocket,omitempty"`
	MCPToken      string            `json:"mcpToken,omitempty"`
	MCPName       string            `json:"mcpName,omitempty"`
}

type keptTurn struct {
	Native       string     `json:"native"`
	PromptID     int64      `json:"promptId"`
	StartOffset  int64      `json:"startOffset"`
	UserWritten  bool       `json:"userWritten,omitempty"`
	Model        string     `json:"model,omitempty"`
	Cwd          string     `json:"cwd,omitempty"`
	Level        string     `json:"level,omitempty"`
	Compact      bool       `json:"compact,omitempty"`
	CompactionID string     `json:"compactionId,omitempty"`
	Tools        []app.Tool `json:"tools,omitempty"`
}

func (a *Agent) holds() (string, error) {
	a.held.holdsMu.Lock()
	defer a.held.holdsMu.Unlock()
	if a.held.holdsDir != "" {
		return a.held.holdsDir, nil
	}
	dir := a.cfg.Holds
	var err error
	if dir == "" {
		dir, err = os.MkdirTemp("", "vandra-holds-")
	} else {
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return "", err
	}
	a.held.holdsDir = dir
	return dir, nil
}

func (a *Agent) cleanupHolds() {
	a.held.holdsMu.Lock()
	dir := a.held.holdsDir
	if a.cfg.Holds == "" {
		a.held.holdsDir = ""
	}
	a.held.holdsMu.Unlock()
	if a.cfg.Holds == "" && dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// socket is where this agent's holder serves: one deterministic name per
// plugin directory (or HoldKey when set), so the next plugin finds it.
func (a *Agent) socket() (string, error) {
	mainSock, _, err := a.sockets()
	return mainSock, err
}

func (a *Agent) sockets() (mainSock, inspectSock string, err error) {
	dir, err := a.holds()
	if err != nil {
		return "", "", err
	}
	key := a.cfg.HoldKey
	if key == "" {
		key = a.cfg.Dir
	}
	mainSock, inspectSock = holdSockets(dir, key)
	return mainSock, inspectSock, nil
}

// mcpSocket is a per-session Unix socket path inside the holds directory.
func (a *Agent) mcpSocket() (string, error) {
	dir, err := a.holds()
	if err != nil {
		return "", err
	}
	b := make([]byte, 7)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return filepath.Join(dir, "m"+hex.EncodeToString(b)), nil
}

func (a *Agent) startProc(ctx context.Context) (*acp.Process, error) {
	socket, inspectSock, err := a.sockets()
	if err != nil {
		return nil, err
	}
	if err := endLeftover(ctx, socket); err != nil {
		return nil, err
	}
	env := a.cfg.Command.Env
	if env == nil {
		env = os.Environ()
	}
	tag, _ := json.Marshal(heldTag{Account: a.cfg.AccountID})
	spec := agentprocess.Spec{
		Socket:     socket,
		Name:       a.cfg.Command.Path,
		Args:       a.cfg.Command.Args,
		Env:        env,
		Dir:        a.cfg.Command.Dir,
		Tag:        tag,
		ExtraFiles: a.cfg.ExtraFiles,
	}
	if a.cfg.Inspectable {
		spec.InspectSocket = inspectSock
	}
	return acp.StartHeld(ctx, a.cfg.Holder, spec, a, acp.ConnOptions{DetachErr: app.ErrDetached})
}

func endLeftover(ctx context.Context, socket string) error {
	ctx, cancel := context.WithTimeout(ctx, leftoverTimeout)
	defer cancel()
	for {
		h, err := agentprocess.Attach(ctx, socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return nil
		}
		if err == nil {
			endHeld(ctx, h)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("acpagent: ending the process an earlier Node left: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func endHeld(ctx context.Context, h *agentprocess.Held) {
	go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
	h.CloseInput()
	h.Terminate()
	select {
	case <-h.Done():
	case <-time.After(forceAfter):
		h.Kill()
		select {
		case <-h.Done():
		case <-time.After(forceAfter):
			_ = h.KillAgent()
		case <-ctx.Done():
		}
	}
	h.Forget()
}

// retireHeld terminates h and returns true only when the held agent process
// has demonstrably exited (not merely disconnected from the holder).
func retireHeld(ctx context.Context, h *agentprocess.Held) bool {
	go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
	h.CloseInput()
	h.Terminate()
	waitExit := func(d time.Duration) (done, confirmed bool) {
		select {
		case <-h.Done():
			_, lost := h.Exit()
			return true, lost == nil
		case <-time.After(d):
			return false, false
		case <-ctx.Done():
			return true, false
		}
	}
	for _, escalate := range []func(){h.Kill, func() { _ = h.KillAgent() }} {
		if done, ok := waitExit(forceAfter); done {
			if ok {
				h.Forget()
				return true
			}
			h.Release()
			return false
		}
		escalate()
	}
	if done, ok := waitExit(time.Second); done && ok {
		h.Forget()
		return true
	}
	h.Release()
	return false
}

// syncTag writes the current initialized, open-session, and active-turn state
// to the holder so the next plugin can adopt it after a restart.
func (a *Agent) syncTag(p *proc) {
	if p == nil || p.p.Held() == nil {
		return
	}
	a.writeTag(p, p.p.Held().SetTag)
}

func (a *Agent) writeTag(p *proc, setTag func([]byte) error) {
	// Serialize capture through write. Serializing only the frames would
	// let an older snapshot overwrite a prompt ID saved in the meantime.
	p.tagMu.Lock()
	defer p.tagMu.Unlock()
	a.mu.Lock()
	if a.proc != p {
		a.mu.Unlock()
		return
	}
	turns := make(map[string]keptTurn, len(a.held.active)+len(a.held.detached))
	for id, kt := range a.held.active {
		turns[id] = kt
	}
	for id, dt := range a.held.detached {
		turns[id] = dt.kept
	}
	a.mu.Unlock()
	tag := heldTag{
		Account: a.cfg.AccountID,
		Init:    p.init,
		NextID:  p.p.NextID(),
		Open:    p.open.snapshot(),
		Turns:   turns,
	}
	if b, err := json.Marshal(tag); err == nil {
		_ = setTag(b)
	}
}

// markIfIdle resets the holder's input/output logs once no turns are active.
func (a *Agent) markIfIdle(p *proc) {
	if p == nil || p.p.Held() == nil {
		return
	}
	a.mu.Lock()
	idle := len(a.held.active) == 0 && len(a.held.detached) == 0
	a.mu.Unlock()
	if idle {
		_ = p.p.Held().Mark()
	}
}

func (a *Agent) prepareTurn(p *proc, key string, info turnInfo) {
	if p == nil || p.p.Held() == nil {
		return
	}
	a.mu.Lock()
	first := len(a.held.active) == 0 && len(a.held.detached) == 0
	if a.held.active == nil {
		a.held.active = map[string]keptTurn{}
	}
	a.held.active[key] = keptTurn{
		Native:       info.Native,
		StartOffset:  info.StartOffset,
		UserWritten:  info.Compact,
		Model:        info.Model,
		Cwd:          info.Cwd,
		Level:        info.Level,
		Compact:      info.Compact,
		CompactionID: info.CompactionID,
		Tools:        info.Tools,
	}
	a.mu.Unlock()
	if first {
		_ = p.p.Held().Mark()
	}
	a.syncTag(p)
}

func (a *Agent) setTurnPromptID(p *proc, key string, id int64) {
	if p == nil || p.p.Held() == nil {
		return
	}
	a.mu.Lock()
	if kt, ok := a.held.active[key]; ok {
		kt.PromptID = id
		a.held.active[key] = kt
	}
	a.mu.Unlock()
	a.syncTag(p)
}

func (a *Agent) setTurnStartOffset(p *proc, key string, offset int64) {
	if p == nil || p.p.Held() == nil {
		return
	}
	a.mu.Lock()
	if kt, ok := a.held.active[key]; ok {
		kt.StartOffset = offset
		kt.UserWritten = true
		a.held.active[key] = kt
	} else if dt, ok := a.held.detached[key]; ok {
		dt.kept.StartOffset = offset
		dt.kept.UserWritten = true
	}
	a.mu.Unlock()
	a.syncTag(p)
}

func (a *Agent) updateTurnLevel(p *proc, native, level string) {
	if p == nil || p.p.Held() == nil {
		return
	}
	changed := false
	a.mu.Lock()
	for k, kt := range a.held.active {
		if kt.Native == native {
			kt.Level = level
			a.held.active[k] = kt
			changed = true
		}
	}
	a.mu.Unlock()
	if changed {
		a.syncTag(p)
	}
}

func (a *Agent) turnDetached(ctx context.Context, err error) bool {
	return errors.Is(context.Cause(ctx), app.ErrDetached) || errors.Is(err, app.ErrDetached)
}

func (a *Agent) lostTrack(p *proc) bool {
	if p == nil || p.p.Held() == nil {
		return false
	}
	select {
	case <-p.p.Held().Done():
		_, lost := p.p.Held().Exit()
		return lost != nil
	default:
		return false
	}
}

type sentPrompt struct {
	SessionID string
	Prompt    []acp.ContentBlock
}

// sentBefore scans the holder's input log to learn the highest JSON-RPC
// request ID sent, which session/prompt calls went out, and which agent
// requests (such as permission prompts) were already answered.
func sentBefore(input []byte) (maxID int64, sentPrompts map[int64]sentPrompt, answered map[string]bool) {
	sentPrompts = map[int64]sentPrompt{}
	answered = map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(input))
	sc.Buffer(nil, acp.MaxMessage)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" && len(m.ID) > 0 {
			answered[string(m.ID)] = true
			continue
		}
		if m.Method != "" && len(m.ID) > 0 {
			if id, err := strconv.ParseInt(string(m.ID), 10, 64); err == nil {
				if id > maxID {
					maxID = id
				}
				if m.Method == "session/prompt" {
					var p acp.PromptRequest
					if json.Unmarshal(m.Params, &p) == nil && p.SessionID != "" {
						sentPrompts[id] = sentPrompt{SessionID: p.SessionID, Prompt: p.Prompt}
					}
				}
			}
		}
	}
	return maxID, sentPrompts, answered
}

func (o *openSessions) snapshot() map[string]keptSession {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make(map[string]keptSession, len(o.m))
	for id, s := range o.m {
		ks := keptSession{
			Mode: s.mode, Fallback: s.fallback, Requested: s.requested,
			NamedModels: s.namedModels, PendingModels: s.pendingModels,
		}
		if len(s.config) > 0 {
			ks.Config = make(map[string]string, len(s.config))
			for k, v := range s.config {
				ks.Config[k] = v
			}
		}
		if len(s.categories) > 0 {
			ks.Categories = make(map[string]string, len(s.categories))
			for k, v := range s.categories {
				ks.Categories[k] = v
			}
		}
		if s.mcp != nil && s.mcp.socket != "" {
			ks.MCPSocket = s.mcp.socket
			ks.MCPToken = s.mcp.token
			ks.MCPName = s.mcp.name
		}
		out[id] = ks
	}
	return out
}

func (o *openSessions) restore(id string, ks keptSession) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock++
	cfg := make(map[string]string, len(ks.Config))
	for k, v := range ks.Config {
		cfg[k] = v
	}
	cats := make(map[string]string, len(ks.Categories))
	for k, v := range ks.Categories {
		cats[k] = v
	}
	// Earlier holders could save lists of any length.
	if len(ks.PendingModels) > app.MaxOfferedModels {
		ks.PendingModels = []string{}
	}
	o.m[id] = &openSession{
		mode: ks.Mode, fallback: ks.Fallback, requested: ks.Requested,
		config: cfg, categories: cats, namedModels: ks.NamedModels, pendingModels: ks.PendingModels,
		kept: true, used: o.clock,
	}
}

func (o *openSessions) detachMCP() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range o.m {
		if s.mcp != nil {
			s.mcp.detach()
		}
	}
}
