//go:build !windows

package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// detachClaimTimeout bounds waiting for the Node to call Reattach for a turn
// adopted from an earlier Node's holder; a variable for tests.
var detachClaimTimeout = 2 * time.Minute

var _ app.Reattacher = (*Agent)(nil)

// detachedTurn holds a turn adopted from an earlier Node's holder until
// Reattach claims it (or detachClaimTimeout abandons it).
type detachedTurn struct {
	a         *Agent
	proc      *proc
	key       string
	kept      keptTurn
	file      *lazyFile
	rec       *recorder
	prompt    *acp.AdoptedPrompt
	attached  chan struct{}
	abandoned chan struct{}
	once      sync.Once
	timer     *time.Timer
}

func (d *detachedTurn) update(u acp.SessionUpdate) {
	d.rec.update(u)
}

func (d *detachedTurn) permit(ctx context.Context, r acp.RequestPermissionRequest) (acp.Outcome, error) {
	select {
	case <-d.attached:
		return d.rec.permit(ctx, r)
	case <-d.abandoned:
		return acp.Outcome{}, context.Canceled
	case <-ctx.Done():
		return acp.Outcome{}, context.Cause(ctx)
	}
}

func (d *detachedTurn) attach(ctx context.Context, out app.Output) {
	d.rec.attach(ctx, out)
	d.a.sinks.swap(d.kept.Native, d, d.rec)
	d.once.Do(func() { close(d.attached) })
}

func (d *detachedTurn) closeAbandoned() {
	d.once.Do(func() { close(d.abandoned) })
	d.prompt.Forget()
	d.a.sinks.drop(d.kept.Native, d)
	d.file.Close()
	if s := d.proc.open.get(d.kept.Native); s != nil && s.mcp != nil {
		s.mcp.clearExpecting()
	}
}

// Detach stops this plugin for a Node restart: when at least one turn is in
// flight, it lets go of the holder and MCP listeners so the ACP process
// carries on for the next plugin; with nothing running, it ends the process
// and holder cleanly.
func (a *Agent) Detach() {
	a.mu.Lock()
	p := a.proc
	keep := p != nil && p.p.Held() != nil && (len(a.held.active) > 0 || len(a.held.detached) > 0)
	if !keep {
		a.mu.Unlock()
		a.Close()
		return
	}
	detached := a.held.detached
	a.proc = nil
	a.cur.Store(nil)
	a.held.active = nil
	a.held.detached = nil
	a.mu.Unlock()

	for _, dt := range detached {
		if dt.timer != nil {
			dt.timer.Stop()
		}
		dt.file.Close()
	}
	p.open.detachMCP()
	p.p.Detach()
}

// Reattach follows a turn left running by an earlier Node, streaming updates
// and finishing the transcript once the prompt ends; returns app.ErrNoTurn if
// no held turn exists for s.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	defer a.enterTurn()()
	p, dt, err := a.claimDetached(ctx, s)
	if err != nil {
		return err
	}
	defer dt.file.Close()
	dt.attach(ctx, out)
	if list, ok := a.commands.get(dt.kept.Native); ok {
		if err := out.Commands(list); err != nil {
			return err
		}
	}
	tools := dt.kept.Tools
	if len(tools) == 0 {
		tools = s.Tools
	}
	if open := p.open.get(dt.kept.Native); open != nil && open.mcp != nil {
		defer open.mcp.serve(ctx, tools, out)()
	}
	res, err := dt.prompt.Wait(ctx)
	if a.turnDetached(ctx, err) {
		a.left.Store(dt.kept.Native, struct{}{})
		a.sinks.drop(dt.kept.Native, dt.rec)
		// Leave dt.key in a.held.active so Agent.Detach() keeps the holder alive.
		return app.ErrDetached
	}
	if a.Used != nil && res.Usage != nil {
		a.Used(*res.Usage)
	}
	a.sinks.drop(dt.kept.Native, dt.rec)
	interrupted := ctx.Err() != nil || res.StopReason == acp.StopCancelled
	if err == nil || interrupted {
		dt.rec.flushPendingUser()
	}
	ferr := dt.rec.finish()
	serr := dt.rec.stop(res, interrupted)
	a.finishTurn(p, dt.key)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.lostTrack(p) {
			return app.ErrLostTrack
		}
		return a.failed(p, err)
	}
	if interrupted {
		return context.Canceled
	}
	return errors.Join(ferr, serr)
}

func (a *Agent) claimDetached(ctx context.Context, s app.SessionRef) (*proc, *detachedTurn, error) {
	if err := a.lockStopped(ctx); err != nil {
		return nil, nil, err
	}
	if dt, key := a.findDetachedLocked(s); dt != nil {
		delete(a.held.detached, key)
		if a.held.active == nil {
			a.held.active = map[string]keptTurn{}
		}
		a.held.active[key] = dt.kept
		a.mu.Unlock()
		if dt.timer != nil {
			dt.timer.Stop()
		}
		return dt.proc, dt, nil
	}
	if a.proc == nil {
		if _, err := a.adoptHeldLocked(ctx); err != nil {
			a.mu.Unlock()
			return nil, nil, err
		}
	}
	if dt, key := a.findDetachedLocked(s); dt != nil {
		delete(a.held.detached, key)
		if a.held.active == nil {
			a.held.active = map[string]keptTurn{}
		}
		a.held.active[key] = dt.kept
		a.mu.Unlock()
		if dt.timer != nil {
			dt.timer.Stop()
		}
		return dt.proc, dt, nil
	}
	a.mu.Unlock()
	return nil, nil, app.ErrNoTurn
}

func (a *Agent) findDetachedLocked(s app.SessionRef) (*detachedTurn, string) {
	if s.ID != "" {
		if dt := a.held.detached[s.ID]; dt != nil {
			return dt, s.ID
		}
	}
	if s.Native != "" {
		if dt := a.held.detached[s.Native]; dt != nil {
			return dt, s.Native
		}
		for k, dt := range a.held.detached {
			if dt.kept.Native == s.Native {
				return dt, k
			}
		}
	}
	return nil, ""
}

// adoptHeldLocked attaches to a holder left by an earlier Node if one serves
// our socket with at least one sent in-flight turn. A holder with nothing to
// hold is ended and forgotten. Called with a.mu held.
func (a *Agent) adoptHeldLocked(ctx context.Context) (*proc, error) {
	socket, err := a.socket()
	if err != nil {
		return nil, err
	}
	h, err := agentprocess.Attach(ctx, socket)
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tag heldTag
	if json.Unmarshal(h.Tag, &tag) != nil {
		endHeld(ctx, h)
		return nil, nil
	}
	if tag.Account != a.cfg.AccountID {
		h.Release()
		return nil, fmt.Errorf("acpagent: held process belongs to account %q, not %q", tag.Account, a.cfg.AccountID)
	}
	maxInID, sentPrompts, answered := sentBefore(h.Input)
	valid := make(map[string]keptTurn, len(tag.Turns))
	toolsByNative := map[string][]app.Tool{}
	for key, kt := range tag.Turns {
		if kt.Native == "" || kt.PromptID <= 0 {
			continue
		}
		if !h.Lost && sentPrompts[kt.PromptID].SessionID != kt.Native {
			continue
		}
		valid[key] = kt
		toolsByNative[kt.Native] = kt.Tools
	}
	if len(valid) == 0 {
		endHeld(ctx, h)
		return nil, nil
	}
	open := newOpenSessions()
	for native, ks := range tag.Open {
		open.restore(native, ks)
		if a.CheckResumedModel {
			// Confirming the model may echo the old session's explicit effort.
			open.markEffortDirty(native)
		}
		if ks.MCPSocket != "" && ks.MCPToken != "" {
			if m, merr := newMCPAt(ks.MCPSocket, ks.MCPToken, ks.MCPName, toolsByNative[native]); merr == nil {
				if _, active := toolsByNative[native]; active {
					m.expectTurn()
				}
				open.setMCP(native, m)
			}
		}
	}
	p := &proc{init: tag.Init, open: open}
	if a.held.detached == nil {
		a.held.detached = map[string]*detachedTurn{}
	}
	prompts := make([]*acp.AdoptedPrompt, 0, len(valid))
	for key, kt := range valid {
		skipWrites := 0
		if !h.Lost {
			skipWrites = countLinesAfter(a.transcriptPath(kt.Native), kt.StartOffset)
		}
		f := &lazyFile{path: a.transcriptPath(kt.Native)}
		rec := newRecorder(a, f, nil)
		rec.offered = kt.Tools
		if s := open.get(kt.Native); s != nil && s.mcp != nil {
			rec.mcpServer = s.mcp.name
		}
		rec.id = kt.Native
		rec.prompting = true
		rec.model = kt.Model
		rec.cwd = kt.Cwd
		rec.level = kt.Level
		if !kt.Compact && !kt.UserWritten {
			if skipWrites > 0 {
				// The earlier plugin wrote the user line before exiting
				// (before syncTag recorded the new StartOffset); advance
				// StartOffset past that user line so a subsequent reattach
				// does not count it against replayed agent writes.
				skipWrites--
				kt.UserWritten = true
				if nextOff := offsetAfterFirstLine(a.transcriptPath(kt.Native), kt.StartOffset); nextOff > kt.StartOffset {
					kt.StartOffset = nextOff
				}
			} else if u, ok := userLineFromBlocks(sentPrompts[kt.PromptID].Prompt); ok {
				rec.setPendingUser(u, func() int64 {
					return fileSize(f.path)
				}, func(off int64) {
					a.setTurnStartOffset(p, key, off)
				})
			}
		}
		rec.skipWrites = skipWrites
		if kt.Compact && kt.CompactionID != "" {
			rec.compaction = &line{ID: kt.CompactionID, At: now(), Kind: lineCompaction}
		}
		ap := acp.NewAdoptedPrompt(kt.Native, kt.PromptID)
		dt := &detachedTurn{
			a:         a,
			proc:      p,
			key:       key,
			kept:      kt,
			file:      f,
			rec:       rec,
			prompt:    ap,
			attached:  make(chan struct{}),
			abandoned: make(chan struct{}),
		}
		if err := a.sinks.claim(kt.Native, dt); err != nil {
			continue
		}
		a.held.detached[key] = dt
		prompts = append(prompts, ap)
		dt.timer = time.AfterFunc(detachClaimTimeout, func() { a.abandonDetached(key, dt) })
	}
	if len(prompts) == 0 {
		open.closeMCP()
		endHeld(ctx, h)
		return nil, nil
	}
	nextID := max(tag.NextID, maxInID)
	p.p = acp.AttachHeld(h, a, acp.ConnOptions{
		NextID:    nextID,
		Answered:  answered,
		DetachErr: app.ErrDetached,
		Prompts:   prompts,
	})
	a.proc = p
	a.cur.Store(p)
	return p, nil
}

func (a *Agent) abandonDetached(key string, dt *detachedTurn) {
	a.mu.Lock()
	if a.held.detached[key] != dt {
		a.mu.Unlock()
		return
	}
	delete(a.held.detached, key)
	a.mu.Unlock()
	dt.closeAbandoned()
	_ = dt.proc.p.Cancel(dt.kept.Native)
	a.syncTag(dt.proc)
	a.markIfIdle(dt.proc)
	a.notifyIdle()
}

func (a *Agent) clearDetachedLocked() {
	detached := a.held.detached
	a.held.detached = nil
	a.held.active = nil
	for _, dt := range detached {
		if dt.timer != nil {
			dt.timer.Stop()
		}
		dt.closeAbandoned()
	}
}

func (a *Agent) finishTurn(p *proc, key string) {
	a.mu.Lock()
	delete(a.held.active, key)
	idle := len(a.held.active) == 0 && len(a.held.detached) == 0
	var dead *proc
	if idle && a.proc == p {
		select {
		case <-p.p.Done():
			dead = p
			a.proc = nil
			a.cur.Store(nil)
		default:
		}
	}
	a.mu.Unlock()
	if dead != nil {
		dead.open.closeMCP()
		dead.p.Close()
		return
	}
	a.syncTag(p)
	if idle {
		a.markIfIdle(p)
	}
}

// userLineFromBlocks reconstructs a user transcript line from the
// session/prompt blocks recorded in the holder's input log.
func userLineFromBlocks(blocks []acp.ContentBlock) (line, bool) {
	u := line{ID: newID(), At: now(), Kind: lineUser}
	imgBytes := 0
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if len(u.Text)+len(b.Text) <= maxText {
				u.Text += b.Text
			}
		case "image":
			if data, err := decodeBase64(b.Data); err == nil && len(data) > 0 && len(u.Images) < maxMessageImages && imgBytes+len(data) <= maxImages {
				u.Images = append(u.Images, image{MimeType: b.MimeType, Data: data})
				imgBytes += len(data)
			}
		}
	}
	return u, u.Text != "" || len(u.Images) > 0
}

// countLinesAfter counts complete newline-terminated lines written to path
// starting at byte offset.
func countLinesAfter(path string, offset int64) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return 0
		}
	}
	r := bufio.NewReaderSize(f, 32<<10)
	n := 0
	for {
		_, err := r.ReadSlice('\n')
		if err == nil {
			n++
			continue
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return n
	}
}

// offsetAfterFirstLine returns the byte offset immediately after the first
// newline-terminated line starting at offset, or offset if none exists.
func offsetAfterFirstLine(path string, offset int64) int64 {
	f, err := os.Open(path)
	if err != nil {
		return offset
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return offset
		}
	}
	r := bufio.NewReaderSize(f, 32<<10)
	var read int64
	for {
		chunk, err := r.ReadSlice('\n')
		read += int64(len(chunk))
		if err == nil {
			return offset + read
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return offset
	}
}
