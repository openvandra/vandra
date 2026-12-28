package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// MaxTerminalInput bounds one input write forwarded to a live terminal
	// (matches herdr-core's 16 KiB stream chunk).
	MaxTerminalInput = 16 << 10
	// MaxTerminalOutput bounds one screen update pushed from a plugin terminal
	// (matches herdr's 64 KiB watch credit).
	MaxTerminalOutput = 64 << 10
	// MaxTerminalDimension bounds terminal columns and rows (matches herdr's 1000 cap).
	MaxTerminalDimension = 1000
	// MaxTerminalHistory bounds scrollback lines requested on attach.
	MaxTerminalHistory = 10000
	// MaxTerminalCellPixels bounds reported cell pixel dimensions in Display facts.
	MaxTerminalCellPixels = 1000
	// MaxTerminalShellName bounds the shell/program label reported by a terminal screen.
	MaxTerminalShellName = 256
	// MaxTerminalReason bounds the structured end reason reported by a terminal screen.
	MaxTerminalReason = 64
	// MaxTerminalViewers bounds concurrent terminal viewers per Node
	// (matches herdr's 32 parked hold cap).
	MaxTerminalViewers = 32
	// MaxTerminalPutBytes bounds one file placed into a terminal via Cmd+V / drop
	// (matches herdr-core's 8 MiB put limit).
	MaxTerminalPutBytes = 8 << 20
	// MaxTerminalPutFiles bounds files pasted or dropped into a terminal at once
	// (matches Vandra's maxAttachments and herdr-core's 16 concurrent transfers).
	MaxTerminalPutFiles = maxAttachments
	// terminalInputWireSlack covers protobuf envelope overhead beyond MaxTerminalInput.
	terminalInputWireSlack = 64
)

// TerminalAgent runs only in its interactive CLI, in a project's session PTY.
type TerminalAgent interface {
	TerminalProgram() string
	TerminalPromptFlag() string
	TerminalResumeFlag() string
}

// TerminalDisplay reports a viewer's colors (#rrggbb) and cell size in pixels
// for answering program color and geometry queries.
type TerminalDisplay struct {
	FG         string
	BG         string
	Cursor     string
	CellWidth  int
	CellHeight int
}

// TerminalFacts carries updated viewer display facts and an optional preferred
// grid (updated without claiming size control).
type TerminalFacts struct {
	Display TerminalDisplay
	Cols    int
	Rows    int
}

// TerminalScreen is one screen update from a plugin-hosted live terminal.
type TerminalScreen struct {
	Data     []byte
	Running  bool
	Restart  bool
	Shell    string
	Cols     int
	Rows     int
	Leader   bool
	Reason   string
	ExitCode *int32
	Signal   *int32
}

// TerminalOpenOptions configures a viewer's attachment to a plugin terminal.
type TerminalOpenOptions struct {
	Cols    int
	Rows    int
	Observe bool
	History int
	Resumed bool
	Display TerminalDisplay
}

// ValidateTerminalDisplay checks hex colors (#rrggbb) and cell pixel bounds.
func ValidateTerminalDisplay(d TerminalDisplay) error {
	for _, c := range []string{d.FG, d.BG, d.Cursor} {
		if c != "" && !isHexColor(c) {
			return invalid("invalid terminal display color")
		}
	}
	if d.CellWidth < 0 || d.CellHeight < 0 || d.CellWidth > MaxTerminalCellPixels || d.CellHeight > MaxTerminalCellPixels || (d.CellWidth == 0) != (d.CellHeight == 0) {
		return invalid("invalid terminal display cell size")
	}
	return nil
}

// ValidateTerminalOpenOptions checks initial attach bounds.
func ValidateTerminalOpenOptions(opts TerminalOpenOptions) error {
	if opts.Cols < 0 || opts.Rows < 0 || opts.Cols > MaxTerminalDimension || opts.Rows > MaxTerminalDimension || (opts.Cols == 0) != (opts.Rows == 0) {
		return invalid("invalid terminal size")
	}
	if opts.History < 0 || opts.History > MaxTerminalHistory {
		return invalid("invalid terminal history")
	}
	return ValidateTerminalDisplay(opts.Display)
}

// ValidateTerminalFacts checks updated display facts and optional preferred grid.
func ValidateTerminalFacts(f TerminalFacts) error {
	if f.Cols < 0 || f.Rows < 0 || f.Cols > MaxTerminalDimension || f.Rows > MaxTerminalDimension || (f.Cols == 0) != (f.Rows == 0) {
		return invalid("invalid terminal size")
	}
	return ValidateTerminalDisplay(f.Display)
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// TerminalStream is one viewer's attachment to a plugin-hosted live terminal.
// Close detaches the viewer without stopping the underlying session; Stop
// explicitly terminates the terminal process.
type TerminalStream interface {
	Stream(ctx context.Context, send func(TerminalScreen) error) error
	Write(ctx context.Context, data []byte, automatic bool) error
	Resize(ctx context.Context, cols, rows int, typing bool) error
	ReleaseSize(ctx context.Context) error
	Focus(ctx context.Context, focused bool) error
	UpdateFacts(ctx context.Context, facts TerminalFacts) error
	PutFile(ctx context.Context, file File) error
	Stop(ctx context.Context) error
	Close() error
}

// TerminalStreamer is an Agent whose sessions can attach to a live terminal
// hosted by its plugin alongside the structured conversation.
type TerminalStreamer interface {
	OpenTerminal(ctx context.Context, s SessionRef, opts TerminalOpenOptions) (TerminalStream, error)
}

type pluginTerminalViewer struct {
	cancel                context.CancelFunc
	openVersion           uint64
	pendingArchiveVersion uint64
	bound                 bool
	openSeq               uint64
	retired               bool
}

type pluginTerminalTrack struct {
	mu      sync.Mutex
	next    uint64
	seq     uint64
	viewers map[string]map[uint64]*pluginTerminalViewer
}

func (t *pluginTerminalTrack) add(sessionID string, cancel context.CancelFunc) (uint64, func(), bool) {
	t.mu.Lock()
	if t.viewers == nil {
		t.viewers = make(map[string]map[uint64]*pluginTerminalViewer)
	}
	if len(t.viewers[sessionID]) >= MaxTerminalViewers {
		t.mu.Unlock()
		return 0, nil, false
	}
	t.next++
	id := t.next
	if t.viewers[sessionID] == nil {
		t.viewers[sessionID] = make(map[uint64]*pluginTerminalViewer)
	}
	t.viewers[sessionID][id] = &pluginTerminalViewer{cancel: cancel}
	t.mu.Unlock()
	return id, func() {
		t.mu.Lock()
		if m := t.viewers[sessionID]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(t.viewers, sessionID)
			}
		}
		t.mu.Unlock()
	}, true
}

// setVersion binds a viewer to the session row version it observed on open.
// Returns false (and cancels the viewer) if an archive at a newer version
// already arrived while opening or the viewer was already retired.
func (t *pluginTerminalTrack) setVersion(sessionID string, viewerID, openVersion uint64) bool {
	var cancel context.CancelFunc
	bound := false
	t.mu.Lock()
	if m := t.viewers[sessionID]; m != nil {
		if v := m[viewerID]; v != nil && !v.retired {
			if v.pendingArchiveVersion > openVersion {
				v.retired = true
				cancel = v.cancel
			} else {
				v.openVersion = openVersion
				v.bound = true
				bound = true
			}
		}
	}
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		return false
	}
	return bound
}

// nextSeq allocates a monotonic sequence point inside a serialized state tx.
func (t *pluginTerminalTrack) nextSeq() uint64 {
	t.mu.Lock()
	t.seq++
	s := t.seq
	t.mu.Unlock()
	return s
}

// bindTxSeq records the serialized authorization tx order for an opening viewer.
func (t *pluginTerminalTrack) bindTxSeq(sessionID string, viewerID uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.viewers[sessionID]
	if m == nil {
		return false
	}
	v := m[viewerID]
	if v == nil || v.retired {
		return false
	}
	t.seq++
	v.openSeq = t.seq
	return true
}

// retireBeforeSeq cancels viewers whose authorization tx ran before archiveSeq,
// preserving viewers that had not yet authorized (and may authorize post-restore)
// as well as viewers authorized after archiveSeq. Retired viewers stay tracked
// until their stream exits and untrack runs so provider switches wait for close.
func (t *pluginTerminalTrack) retireBeforeSeq(sessionID string, archiveSeq uint64) {
	var cancels []context.CancelFunc
	t.mu.Lock()
	if m := t.viewers[sessionID]; m != nil {
		for _, v := range m {
			if !v.retired && v.openSeq > 0 && v.openSeq < archiveSeq {
				v.retired = true
				cancels = append(cancels, v.cancel)
			}
		}
	}
	t.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (t *pluginTerminalTrack) has(sessionID string) bool {
	t.mu.Lock()
	n := len(t.viewers[sessionID])
	t.mu.Unlock()
	return n > 0
}

func (t *pluginTerminalTrack) snapshot() map[string][]uint64 {
	t.mu.Lock()
	snap := make(map[string][]uint64, len(t.viewers))
	for sessionID, m := range t.viewers {
		ids := make([]uint64, 0, len(m))
		for id, v := range m {
			if !v.retired {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			snap[sessionID] = ids
		}
	}
	t.mu.Unlock()
	return snap
}

// retireBefore cancels every viewer of sessionID opened before archiveVersion,
// preserving viewers opened at or after archiveVersion (e.g. after a restore).
func (t *pluginTerminalTrack) retireBefore(sessionID string, archiveVersion uint64) {
	var cancels []context.CancelFunc
	t.mu.Lock()
	if m := t.viewers[sessionID]; m != nil {
		for _, v := range m {
			if v.retired {
				continue
			}
			if !v.bound {
				if archiveVersion > v.pendingArchiveVersion {
					v.pendingArchiveVersion = archiveVersion
				}
				continue
			}
			if v.openVersion < archiveVersion {
				v.retired = true
				cancels = append(cancels, v.cancel)
			}
		}
	}
	t.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (t *pluginTerminalTrack) retireIDs(sessionID string, ids []uint64) {
	var cancels []context.CancelFunc
	t.mu.Lock()
	if m := t.viewers[sessionID]; m != nil {
		for _, id := range ids {
			if v, ok := m[id]; ok && !v.retired {
				v.retired = true
				cancels = append(cancels, v.cancel)
			}
		}
	}
	t.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

const terminalPrompts = "terminal-prompts"

// Prompts cannot include NUL. Archive can delete this claim while a holder starts.
const terminalPromptClaim = "\x00"

func terminalAvailable(t TerminalAgent) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && t != nil && filepath.IsAbs(t.TerminalProgram())
}

func (a *App) openAgentTerminal(ctx context.Context, id string, opts TerminalOpenOptions, ch state.Channel) error {
	var native bool
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		native = s.GetNativeTerminal()
		return nil
	})
	if err != nil {
		return err
	}
	if !native {
		return a.openPluginTerminal(ctx, id, opts, ch)
	}
	if opts.Observe {
		return invalid("observe mode is only supported for live plugin terminals")
	}
	if _, busy := a.terminalViewers.LoadOrStore(id, false); busy {
		return &state.Rejection{Code: "busy", Message: "another device is using this terminal"}
	}
	defer a.terminalViewers.Delete(id)
	h, titles, err := a.startAgentTerminal(ctx, id)
	if err != nil {
		return err
	}
	defer h.Release()
	if titles != nil {
		defer titles.detached.Store(true)
	}
	return followTerminal(ctx, h, ch, titles, a.stageTerminalPut)
}

func (a *App) stageTerminalPut(blob, name string) (File, error) {
	if a.Uploads == "" {
		return File{}, &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
	}
	atts, err := a.up().attach("", []*apppb.Attachment{{Blob: blob, Name: name}})
	if err != nil {
		return File{}, err
	}
	if atts[0].GetSize() > MaxTerminalPutBytes {
		return File{}, &state.Rejection{Code: "too_large", Message: "file exceeds 8 MiB terminal limit"}
	}
	files, err := a.up().files("", atts)
	if err != nil {
		return File{}, err
	}
	return files[0], nil
}

func shellQuoteTerminalPath(p string) string {
	return shellQuoteTerminalPathFor(p, runtime.GOOS)
}

func shellQuoteTerminalPathFor(p, goos string) string {
	if goos == "windows" {
		needsQuote := len(p) == 0
		for i := 0; i < len(p) && !needsQuote; i++ {
			switch p[i] {
			case ' ', '\t', '"', '&', '|', '<', '>', '^', '(', ')', '%', '!', ';', ',', '=':
				needsQuote = true
			}
		}
		if !needsQuote {
			return p + " "
		}
		return `"` + strings.ReplaceAll(p, `"`, `""`) + `" `
	}
	safe := len(p) > 0
	for i := 0; i < len(p) && safe; i++ {
		c := p[i]
		safe = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '/' || c == '@' || c == ':' || c == '+' || c == '-'
	}
	if safe {
		return p + " "
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "' "
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func (a *App) openPluginTerminal(ctx context.Context, id string, opts TerminalOpenOptions, ch state.Channel) error {
	if err := ValidateTerminalOpenOptions(opts); err != nil {
		return err
	}
	viewCtx, viewCancel := context.WithCancel(ctx)
	defer viewCancel()
	// Register before reading session state so a concurrent archive cannot miss this viewer.
	viewerID, untrack, ok := a.pluginTerminals.add(id, viewCancel)
	if !ok {
		return &state.Rejection{Code: "busy", Message: "too many terminal viewers"}
	}
	defer untrack()
	var sessionRef SessionRef
	var l *lease
	var streamer TerminalStreamer
	var reservedAccount string
	var openVersion uint64
	releaseOpen := func() {
		if l != nil {
			l.release()
			l = nil
		}
		if reservedAccount != "" {
			a.endAccountTerminal(reservedAccount)
			reservedAccount = ""
		}
	}
	defer releaseOpen()
	const maxOpenAttempts = 4
	var coherent bool
	for range maxOpenAttempts {
		// Read row version before and after the read-only authorization tx so
		// openVersion is provably bound to the exact snapshot used to build sessionRef.
		rowBefore, okBefore, err := a.srv.Get(viewCtx, sessions, id)
		if err != nil {
			return err
		}
		if !okBefore {
			return &state.Rejection{Code: "not_found", Message: "no session " + id}
		}
		err = a.srv.Update(viewCtx, func(tx state.Tx) error {
			releaseOpen()
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			if s.GetUnlisted() {
				return invalid("session is archived")
			}
			if s.GetNativeTerminal() {
				return invalid("session uses a native terminal")
			}
			if a.isSwitching(id) {
				return &state.Rejection{Code: "busy", Message: "session is switching accounts; retry after it finishes"}
			}
			acquired, _ := a.gens.tryAcquire(s.GetAgent())
			if acquired == nil {
				return &state.Rejection{Code: "unavailable", Message: "terminal agent unavailable"}
			}
			t, ok := as[TerminalStreamer](acquired.Agent)
			if !ok {
				acquired.release()
				return invalid("session has no live terminal")
			}
			if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_PERSON); err != nil {
				acquired.release()
				return err
			}
			r := ref(s)
			p, gone, err := a.provider(tx, s)
			if err != nil {
				acquired.release()
				return err
			}
			if gone {
				acquired.release()
				return invalid("the provider this session uses was removed or no longer serves its agent: choose another")
			}
			if p != nil && isLocalAgentAccount(p.Kind) {
				if err := a.beginAccountTerminal(p.ID); err != nil {
					acquired.release()
					return err
				}
				reservedAccount = p.ID
			}
			r.Provider = p
			l, streamer, sessionRef = acquired, t, r
			if !a.pluginTerminals.bindTxSeq(id, viewerID) {
				releaseOpen()
				return invalid("session is archived")
			}
			return nil
		})
		if err != nil {
			return err
		}
		rowAfter, okAfter, err := a.srv.Get(viewCtx, sessions, id)
		if err != nil {
			return err
		}
		if !okAfter {
			return invalid("session is archived")
		}
		if rowAfter.Version == rowBefore.Version {
			openVersion = rowBefore.Version
			coherent = true
			break
		}
		releaseOpen()
	}
	if !coherent {
		return &state.Rejection{Code: "busy", Message: "session changed while opening terminal; retry"}
	}
	if !a.pluginTerminals.setVersion(id, viewerID, openVersion) {
		return invalid("session is archived")
	}
	stream, err := streamer.OpenTerminal(viewCtx, sessionRef, opts)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	var authorize, authorizeStop func(context.Context) error
	if !opts.Observe {
		authorize = func(checkCtx context.Context) error {
			return a.srv.Update(checkCtx, func(tx state.Tx) error {
				s, err := loadSession(tx, id)
				if err != nil {
					return err
				}
				if s.GetUnlisted() {
					return invalid("session is archived")
				}
				return a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_PERSON)
			})
		}
		// Terminating an already-running process does not require ongoing
		// account use permission (matching process.stop), so a permanent device
		// can still stop a live terminal after account access is revoked.
		authorizeStop = func(checkCtx context.Context) error {
			return a.srv.Update(checkCtx, func(tx state.Tx) error {
				s, err := loadSession(tx, id)
				if err != nil {
					return err
				}
				if s.GetUnlisted() {
					return invalid("session is archived")
				}
				return nil
			})
		}
	}
	return followPluginTerminal(viewCtx, stream, opts.Observe, ch, a.stageTerminalPut, authorize, authorizeStop)
}

func followPluginTerminal(ctx context.Context, stream TerminalStream, observe bool, ch state.Channel, stage func(blob, name string) (File, error), authorize, authorizeStop func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan struct{})
	var readyOnce sync.Once
	var lastRunning atomic.Bool
	lastRunning.Store(true)
	input := make(chan error, 1)
	go func() {
		input <- receiveTerminal(ctx, ch, func(in *apppb.TerminalInput) error {
			select {
			case <-ready:
			case <-ctx.Done():
				return ctx.Err()
			}
			if observe {
				return invalid("terminal is in observe mode")
			}
			switch act := in.Action.(type) {
			case *apppb.TerminalInput_Data:
				if authorize != nil {
					if err := authorize(ctx); err != nil {
						return err
					}
				}
				return stream.Write(ctx, act.Data, false)
			case *apppb.TerminalInput_Automatic:
				if authorize != nil {
					if err := authorize(ctx); err != nil {
						return err
					}
				}
				return stream.Write(ctx, act.Automatic, true)
			case *apppb.TerminalInput_Size:
				return stream.Resize(ctx, int(act.Size.Cols), int(act.Size.Rows), act.Size.Typing)
			case *apppb.TerminalInput_Release:
				return stream.ReleaseSize(ctx)
			case *apppb.TerminalInput_Focus:
				return stream.Focus(ctx, act.Focus)
			case *apppb.TerminalInput_Facts:
				return stream.UpdateFacts(ctx, terminalFactsFromProto(act.Facts))
			case *apppb.TerminalInput_Put:
				if authorize != nil {
					if err := authorize(ctx); err != nil {
						return err
					}
				}
				file, err := stage(act.Put.GetBlob(), act.Put.GetName())
				if err != nil {
					return err
				}
				return stream.PutFile(ctx, file)
			case *apppb.TerminalInput_Stop:
				if authorizeStop != nil {
					if err := authorizeStop(ctx); err != nil {
						return err
					}
				}
				return stream.Stop(ctx)
			}
			return nil
		})
	}()
	output := make(chan error, 1)
	outputDone := make(chan struct{})
	go func() {
		defer close(outputDone)
		output <- stream.Stream(ctx, func(sc TerminalScreen) error {
			if len(sc.Data) > MaxTerminalOutput {
				return errors.New("terminal output too large")
			}
			if len(sc.Shell) > MaxTerminalShellName {
				return errors.New("terminal shell name too long")
			}
			if sc.Cols < 0 || sc.Rows < 0 || sc.Cols > MaxTerminalDimension || sc.Rows > MaxTerminalDimension || (sc.Cols == 0) != (sc.Rows == 0) {
				return errors.New("invalid terminal screen size")
			}
			reason := truncateUTF8(sc.Reason, MaxTerminalReason)
			lastRunning.Store(sc.Running)
			readyOnce.Do(func() { close(ready) })
			return sendScreen(ctx, ch, &apppb.TerminalScreen{
				Data:     sc.Data,
				Running:  sc.Running,
				Restart:  sc.Restart,
				Shell:    sc.Shell,
				Cols:     uint32(sc.Cols),
				Rows:     uint32(sc.Rows),
				Leader:   sc.Leader,
				Reason:   reason,
				ExitCode: sc.ExitCode,
				Signal:   sc.Signal,
			})
		})
	}()
	select {
	case <-ctx.Done():
		<-outputDone
		return context.Cause(ctx)
	case err := <-input:
		cancel()
		<-outputDone
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	case err := <-output:
		if err != nil {
			return err
		}
		if lastRunning.Load() {
			return sendScreen(ctx, ch, &apppb.TerminalScreen{})
		}
		return nil
	}
}

func (a *App) startAgentTerminal(ctx context.Context, id string) (*agentprocess.Held, *terminalTitleWatch, error) {
	a.terminalLifecycle.Lock()
	defer a.terminalLifecycle.Unlock()
	var s *apppb.Session
	var program string
	var args, searchPath []string
	var claimed []byte
	var names bool
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		s, err = loadSession(tx, id)
		if err != nil {
			return err
		}
		if !s.NativeTerminal || s.Unlisted {
			return invalid("session has no active native terminal")
		}
		lease, _ := a.gens.tryAcquire(s.Agent)
		if lease == nil {
			return &state.Rejection{Code: "unavailable", Message: "terminal agent unavailable"}
		}
		defer lease.release()
		t, _ := as[TerminalAgent](lease.Agent)
		if a.TerminalHolds == "" || !terminalAvailable(t) {
			return invalid("native terminal unavailable")
		}
		if a.gens.unreported(lease.generation) {
			return invalid("the agent has not reported its account yet")
		}
		if err := mayRunOwn(tx, s.Agent, ""); err != nil {
			return err
		}
		if err := mayUse(tx, s.Agent, apppb.AgentUse_AGENT_USE_PERSON); err != nil {
			return err
		}
		prompt, pending, err := tx.Get(terminalPrompts, id)
		if err != nil {
			return err
		}
		program, searchPath = t.TerminalProgram(), lease.searchPath
		_, names = as[TerminalNamer](lease.Agent)
		if s.Native != "" {
			flag := t.TerminalResumeFlag()
			if flag == "" {
				return invalid("terminal agent cannot resume a conversation")
			}
			args = append(args, flag+"="+s.Native)
		}
		if !pending {
			return nil
		}
		if string(prompt) == terminalPromptClaim {
			// A previous attempt may already have delivered the prompt.
			return tx.Delete(terminalPrompts, id)
		}
		flag := t.TerminalPromptFlag()
		if flag == "" {
			return invalid("terminal agent cannot accept an initial prompt")
		}
		args = append(args, flag+"="+string(prompt))
		claimed = prompt
		return tx.Put(terminalPrompts, id, []byte(terminalPromptClaim))
	})
	if err != nil {
		return nil, nil, err
	}
	h, notStarted, err := a.attachAgentTerminal(ctx, s, program, args, searchPath, claimed != nil)
	if claimed != nil {
		var restore []byte
		if notStarted {
			restore = claimed
		}
		if settleErr := a.settleTerminalPrompt(ctx, id, restore); settleErr != nil {
			if h != nil {
				h.Release()
			}
			return nil, nil, errors.Join(err, settleErr)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	a.terminalViewers.CompareAndSwap(id, false, true)
	var titles *terminalTitleWatch
	if names {
		titles = &terminalTitleWatch{agent: s.Agent, pid: h.Pid, conversation: s.Native}
		titles.touch()
		a.terminalTitles.Store(id, titles)
	}
	return h, titles, nil
}

func (a *App) settleTerminalPrompt(ctx context.Context, id string, restore []byte) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	return a.srv.Update(ctx, func(tx state.Tx) error {
		value, found, err := tx.Get(terminalPrompts, id)
		if err != nil || !found || string(value) != terminalPromptClaim {
			return err
		}
		if restore != nil {
			return tx.Put(terminalPrompts, id, restore)
		}
		return tx.Delete(terminalPrompts, id)
	})
}

func (a *App) attachAgentTerminal(ctx context.Context, s *apppb.Session, program string, args, searchPath []string, initial bool) (*agentprocess.Held, bool, error) {
	if err := os.MkdirAll(a.TerminalHolds, 0o700); err != nil {
		return nil, true, err
	}
	socket := filepath.Join(a.TerminalHolds, "t-"+s.Id+".sock")
	tag, _ := json.Marshal(append([]string{program}, searchPath...))
	h, err := agentprocess.Attach(ctx, socket)
	if err == nil && !bytes.Equal(h.Tag, tag) {
		h.Kill()
		h.Forget()
		err = agentprocess.ErrNotHeld
	}
	if errors.Is(err, agentprocess.ErrNotHeld) {
		if err := a.terminalCapacity(ctx); err != nil {
			return nil, true, err
		}
		env := os.Environ()
		if len(searchPath) > 0 {
			path := strings.Join(searchPath, string(os.PathListSeparator))
			if old := os.Getenv("PATH"); old != "" {
				path += string(os.PathListSeparator) + old
			}
			env = append(env, "PATH="+path)
		}
		if err := ctx.Err(); err != nil {
			return nil, true, err
		}
		if initial {
			// Once starting, wait for the holder's bounded readiness result even if the viewer leaves.
			ctx = context.WithoutCancel(ctx)
		}
		h, err := agentprocess.Hold(ctx, a.Holder, agentprocess.Spec{Terminal: true, Tag: tag, Socket: socket, Name: program, Args: args, Dir: s.Cwd, Env: append(env, "TERM=xterm-256color", "COLORTERM=truecolor")})
		return h, errors.Is(err, agentprocess.ErrNotStarted), err
	}
	return h, err != nil, err
}

const maxNativeTerminals = MaxTerminalViewers

// terminalCapacity runs under terminalLifecycle. Attach removes dead
// sockets and may replace a reader, so only probe detached holders.
func (a *App) terminalCapacity(ctx context.Context) error {
	dir, err := os.Open(a.TerminalHolds)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	live := 0
	for live < maxNativeTerminals {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := dir.Readdirnames(maxNativeTerminals)
		for _, name := range names {
			id := terminalSocketID(name)
			if id == "" {
				continue
			}
			if attached, _ := a.terminalViewers.Load(id); attached != true {
				h, err := agentprocess.Attach(ctx, filepath.Join(a.TerminalHolds, name))
				if errors.Is(err, agentprocess.ErrNotHeld) {
					continue
				}
				if err != nil {
					return err
				}
				h.Release()
			}
			live++
			if live == maxNativeTerminals {
				break
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if errors.Is(err, io.EOF) && live < maxNativeTerminals {
			return nil
		}
	}
	return &state.Rejection{Code: "busy", Message: "too many native terminals"}
}

func terminalSocketID(name string) string {
	body, ok := strings.CutPrefix(name, "t-")
	if !ok {
		return ""
	}
	id, ok := strings.CutSuffix(body, ".sock")
	if ok && validID(id) {
		return id
	}
	return ""
}

// Follow the committed session rows so a rolled-back archive cannot stop a terminal.
// Resubscribe and reconcile open plugin viewers if the watch ends before shutdown.
func (a *App) retireArchivedTerminals(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		sub, err := a.srv.Watch(ctx, sessions, nil)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_ = a.reconcileArchivedPluginTerminals(ctx)
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return
			}
			continue
		}
		if err := a.reconcileArchivedPluginTerminals(ctx); err != nil {
			_ = sub.Close()
			if ctx.Err() != nil {
				return
			}
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return
			}
			continue
		}
		for {
			batch, err := sub.Next(ctx)
			if err != nil {
				break
			}
			for _, row := range batch.Rows {
				if row.Deleted {
					a.pluginTerminals.retireBefore(row.ID, row.Version)
					continue
				}
				var s apppb.Session
				if proto.Unmarshal(row.Data, &s) != nil || !s.Unlisted {
					continue
				}
				if s.NativeTerminal {
					a.retireArchivedTerminal(ctx, s.Id)
				} else {
					a.pluginTerminals.retireBefore(s.Id, row.Version)
				}
			}
		}
		_ = sub.Close()
		if ctx.Err() != nil {
			return
		}
		_ = a.reconcileArchivedPluginTerminals(ctx)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

func (a *App) reconcileArchivedPluginTerminals(ctx context.Context) error {
	var firstErr error
	for id, viewerIDs := range a.pluginTerminals.snapshot() {
		row, ok, err := a.srv.Get(ctx, sessions, id)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		var s apppb.Session
		if !ok {
			a.pluginTerminals.retireIDs(id, viewerIDs)
			continue
		}
		if proto.Unmarshal(row.Data, &s) != nil || s.Unlisted {
			a.pluginTerminals.retireBefore(id, row.Version)
		}
	}
	return firstErr
}

func (a *App) retireArchivedTerminal(ctx context.Context, id string) {
	name := "t-" + id + ".sock"
	a.terminalLifecycle.Lock()
	defer a.terminalLifecycle.Unlock()
	row, ok, err := a.srv.Get(ctx, sessions, id)
	var s apppb.Session
	if err != nil || !ok || proto.Unmarshal(row.Data, &s) != nil || !s.Unlisted {
		return
	}
	a.terminalTitles.Delete(id)
	a.stopTerminalSocket(name)
}

func followTerminal(ctx context.Context, h *agentprocess.Held, ch state.Channel, titles *terminalTitleWatch, stage func(blob, name string) (File, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := make(chan error, 1)
	go func() {
		input <- receiveTerminal(ctx, ch, func(in *apppb.TerminalInput) error {
			switch act := in.Action.(type) {
			case *apppb.TerminalInput_Data:
				return h.WriteContext(ctx, act.Data)
			case *apppb.TerminalInput_Automatic:
				return h.WriteContext(ctx, act.Automatic)
			case *apppb.TerminalInput_Size:
				return h.Resize(int(act.Size.Cols), int(act.Size.Rows))
			case *apppb.TerminalInput_Put:
				file, err := stage(act.Put.GetBlob(), act.Put.GetName())
				if err != nil {
					return err
				}
				return h.WriteContext(ctx, []byte(shellQuoteTerminalPath(file.Path)))
			case *apppb.TerminalInput_Stop:
				h.Kill()
			}
			return nil
		})
	}()
	output := make(chan error, 1)
	go func() {
		buf := make([]byte, 16<<10)
		for {
			n, err := h.Output().Read(buf)
			if n > 0 {
				if titles != nil {
					titles.touch()
				}
				if sendErr := sendScreen(ctx, ch, &apppb.TerminalScreen{Data: buf[:n], Running: true}); sendErr != nil {
					output <- sendErr
					return
				}
			}
			if err != nil {
				output <- err
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case err := <-input:
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	case err := <-output:
		if !errors.Is(err, io.EOF) {
			return err
		}
		<-h.Done()
		exit, err := h.Exit()
		if err != nil {
			return err
		}
		h.Forget()
		if exit.Status != "" {
			return errors.New(exit.Status)
		}
		return sendScreen(ctx, ch, &apppb.TerminalScreen{})
	}
}

// stopTerminals retires even detached PTYs on an explicit Node shutdown.
// A service restart leaves their holders available for reattachment.
func (a *App) stopTerminals() {
	if a.TerminalHolds == "" {
		return
	}
	entries, _ := os.ReadDir(a.TerminalHolds)
	for _, entry := range entries {
		name := entry.Name()
		if terminalSocketID(name) != "" {
			a.stopTerminalSocket(name)
		} else if old, ok := strings.CutPrefix(name, "terminal-"); ok && strings.HasSuffix(old, ".sock") && checkAgentID(strings.TrimSuffix(old, ".sock")) == nil {
			a.stopTerminalSocket(name)
		}
	}
}

func (a *App) stopTerminalSocket(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	h, err := agentprocess.Attach(ctx, filepath.Join(a.TerminalHolds, name))
	if err == nil {
		h.Kill()
		h.Forget()
	}
}
