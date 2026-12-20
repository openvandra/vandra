package acpagent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
)

// maxImages bounds the bytes of pictures a prompt gives the agent as
// such; past it, they are told by their paths.
const maxImages = acp.MaxMessage / 2

// Turn runs one turn of s: on a new session of the agent's, or on the one
// s is bound to, opened again where the program restarted.
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	return a.turn(ctx, s, prompt, out, false)
}

// CompactWith has the agent compact s by the command it offers for it,
// as a turn of its own: shown as a compaction, and leaving how full the
// context is unknown until the next turn.
func (a *Agent) CompactWith(ctx context.Context, s app.SessionRef, out app.Output, command string) error {
	if s.Native == "" {
		return fmt.Errorf("%s: nothing to compact yet", a.cfg.Name)
	}
	return a.turn(ctx, s, app.Prompt{Text: command}, out, true)
}

type turnInfo struct {
	Native       string
	StartOffset  int64
	Model        string
	Cwd          string
	Level        string
	Compact      bool
	CompactionID string
	Tools        []app.Tool
}

func turnKey(s app.SessionRef, native string) string {
	if s.ID != "" {
		return s.ID
	}
	return native
}

func fileSize(path string) int64 {
	if fi, err := os.Stat(path); err == nil {
		return fi.Size()
	}
	return 0
}

func (a *Agent) newSessionMCP(tools []app.Tool) (*mcpServer, error) {
	sock, err := a.mcpSocket()
	if err != nil {
		return nil, err
	}
	return newMCPAt(sock, "", tools)
}

func (a *Agent) turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output, compact bool) error {
	if s.Provider != nil {
		return fmt.Errorf("%s runs only on its own configuration", a.cfg.Name)
	}
	if s.ForkFrom != "" {
		return fmt.Errorf("%s cannot copy a session", a.cfg.Name)
	}
	p, err := a.process(ctx)
	if err != nil {
		return err
	}
	f := &lazyFile{}
	defer f.Close()
	rec := newRecorder(a, f, out)
	rec.turnCtx = ctx
	rec.offered = s.Tools
	rec.id = s.Native
	// A session it goes on with is the turn's from before it is opened
	// again, so that nothing it says meanwhile is taken for a turn of its
	// own; a new session is the turn's once it has its id.
	if s.Native != "" {
		f.path = a.transcriptPath(s.Native)
		if err := a.sinks.claim(s.Native, rec); err != nil {
			return err
		}
		defer a.sinks.drop(s.Native, rec)
		a.left.Delete(s.Native)
	}
	id, err := a.open(ctx, p, s, out, rec)
	if err != nil {
		return err
	}
	if s.Native == "" {
		f.path = a.transcriptPath(id)
		if err := a.sinks.claim(id, rec); err != nil {
			return err
		}
		defer a.sinks.drop(id, rec)
	}
	if a.Started != nil {
		if err := a.Started(ctx, out); err != nil {
			return err
		}
	}
	// Commands said before the turn claimed the session were kept.
	if list, ok := a.commands.get(id); ok {
		if err := out.Commands(list); err != nil {
			return err
		}
	}
	// A compaction takes no level: it runs nothing.
	if !compact {
		if err := a.apply(ctx, p, id, s, out); err != nil {
			return err
		}
	}
	rec.mu.Lock()
	var model string
	if a.ModelOption != "" {
		_, model = p.open.optionID(id, a.ModelOption)
		rec.model = model
	}
	rec.cwd = s.Cwd
	rec.mu.Unlock()
	blocks, user := a.blocks(p, prompt)
	compactionID := ""
	if compact {
		compactionID = user.ID
		rec.compacting(user.ID)
	} else {
		rec.write(user)
	}
	rec.prompt(id)
	if m := p.open.get(id).mcp; m != nil {
		defer m.serve(ctx, s.Tools, out)()
	}
	key := turnKey(s, id)
	a.prepareTurn(p, key, turnInfo{
		Native:       id,
		StartOffset:  fileSize(f.path),
		Model:        model,
		Cwd:          s.Cwd,
		Compact:      compact,
		CompactionID: compactionID,
		Tools:        s.Tools,
	})
	out.Submitted()
	res, err := p.p.PromptWith(ctx, acp.PromptRequest{SessionID: id, Prompt: blocks}, func(reqID int64) {
		a.setTurnPromptID(p, key, reqID)
	})
	if a.turnDetached(ctx, err) {
		a.left.Store(id, struct{}{})
		a.sinks.drop(id, rec)
		return app.ErrDetached
	}
	if a.Used != nil && res.Usage != nil {
		a.Used(*res.Usage)
	}
	a.sinks.drop(id, rec)
	ferr := rec.finish()
	interrupted := ctx.Err() != nil || res.StopReason == acp.StopCancelled
	serr := rec.stop(res, interrupted)
	a.finishTurn(p, key)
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

// open is the agent's session for s: a new one, bound to s, or the one s
// is bound to, resumed or loaded where this program has not opened it.
func (a *Agent) open(ctx context.Context, p *proc, s app.SessionRef, out app.Output, held sink) (string, error) {
	if s.Native == "" {
		m, err := a.newSessionMCP(s.Tools)
		if err != nil {
			return "", err
		}
		keep := false
		defer func() {
			if !keep {
				m.close()
			}
		}()
		server, err := m.config()
		if err != nil {
			return "", err
		}
		setup, err := p.p.NewSession(ctx, s.Cwd, server)
		if err != nil {
			return "", err
		}
		if setup.SessionID == "" {
			return "", fmt.Errorf("%s: session/new gave no session", a.cfg.Name)
		}
		if err := out.Bind(setup.SessionID); err != nil {
			return "", err
		}
		a.opened(p, setup.SessionID, setup, true)
		p.open.setMCP(setup.SessionID, m)
		keep = true
		return setup.SessionID, nil
	}
	if p.open.get(s.Native) != nil {
		return s.Native, nil
	}
	setup, err := a.reopen(ctx, p, s, held)
	if err != nil {
		return "", err
	}
	a.opened(p, s.Native, setup, false)
	return s.Native, nil
}

// reopen opens a session this program has not: resumed where the agent
// can, as resuming starts nothing by itself, or loaded with its replay
// written to a transcript only where there is none yet.
func (a *Agent) reopen(ctx context.Context, p *proc, s app.SessionRef, held sink) (acp.SessionSetup, error) {
	caps := p.init.AgentCapabilities
	switch {
	case caps.CanResume():
		m, err := a.newSessionMCP(s.Tools)
		if err != nil {
			return acp.SessionSetup{}, err
		}
		server, err := m.config()
		if err != nil {
			m.close()
			return acp.SessionSetup{}, err
		}
		setup, err := p.p.ResumeSession(ctx, s.Native, s.Cwd, server)
		if err != nil {
			m.close()
			return setup, err
		}
		p.closeLater(p.open.reserve(s.Native))
		p.open.setMCP(s.Native, m)
		return setup, nil
	case caps.LoadSession:
		return a.load(ctx, p, s.Native, s.Cwd, held, s.Tools...)
	}
	return acp.SessionSetup{}, ErrCannotContinue
}

func (a *Agent) opened(p *proc, id string, setup acp.SessionSetup, fresh bool) {
	if a.Setup != nil {
		a.Setup(setup, fresh)
	}
	_, pushed := p.open.add(id, setup)
	p.closeLater(pushed)
}

// apply puts the session's level, model and effort in force.
func (a *Agent) apply(ctx context.Context, p *proc, id string, s app.SessionRef, out app.Output) error {
	if len(a.Levels) > 0 {
		level := s.Permission
		if level == "" {
			level = a.defaultPermission()
		}
		mode, ok := a.Modes[level]
		if !ok {
			return fmt.Errorf("%s has no level %q", a.cfg.Name, level)
		}
		if p.open.mode(id) != mode {
			if err := p.p.SetMode(ctx, id, mode); err != nil {
				return err
			}
			p.open.setMode(id, mode)
		}
	} else if s.Permission != "" && s.Permission != defaultLevel {
		return fmt.Errorf("%s has no level %q", a.cfg.Name, s.Permission)
	}
	if err := out.Applied(); err != nil {
		return err
	}
	if err := a.applyModel(ctx, p, id, s.Cwd, s.Model); err != nil {
		return err
	}
	if s.Effort == "" {
		return nil
	}
	if a.EffortOption == "" {
		return fmt.Errorf("%s offers no choice of effort", a.cfg.Name)
	}
	// Resolved after the model is: a model can offer its levels under an
	// option of its own.
	configID, cur := p.open.optionID(id, a.EffortOption)
	if cur == s.Effort {
		return nil
	}
	_, err := a.setConfig(ctx, p, id, "effort", configID, s.Effort)
	return err
}

// applyModel puts model in force in the session, or for none the model
// a new session starts on, and checks the agent then runs it: a level
// is not to be set, nor a prompt sent, for a model other than the one
// chosen.
func (a *Agent) applyModel(ctx context.Context, p *proc, id, cwd, model string) error {
	if a.ModelOption == "" {
		if model != "" {
			return fmt.Errorf("%s offers no choice of model", a.cfg.Name)
		}
		return nil
	}
	if model == "" {
		// A session offering no choice of model runs the one it has.
		if a.DefaultModel == nil || !p.open.offers(id, a.ModelOption) {
			return nil
		}
		model = a.DefaultModel()
		if model == "" {
			// A session resumed may be on any model; which is the
			// default only a new one says.
			if err := a.learnDefault(ctx, p, cwd); err != nil {
				return fmt.Errorf("%s: learning its default model: %w", a.cfg.Name, err)
			}
			model = a.DefaultModel()
		}
		if model == "" {
			return fmt.Errorf("%s does not say which model is its default, so the session cannot be returned to it; choose a model", a.cfg.Name)
		}
	}
	configID, cur := p.open.optionID(id, a.ModelOption)
	if cur == model {
		return nil
	}
	opts, err := a.setConfig(ctx, p, id, "model", configID, model)
	if err != nil {
		return err
	}
	var now string
	for _, o := range opts {
		if o.Category == a.ModelOption || o.ID == a.ModelOption {
			now = o.Current()
		}
	}
	if now != model {
		return fmt.Errorf("%s did not switch to model %q: it runs %q", a.cfg.Name, model, now)
	}
	return nil
}

// learnDefault opens an empty session, sending it no prompt, for Setup
// to learn from it the model a new session starts on, and closes it.
func (a *Agent) learnDefault(ctx context.Context, p *proc, cwd string) error {
	setup, err := p.p.NewSession(ctx, cwd)
	if err != nil {
		return err
	}
	if a.Setup != nil {
		a.Setup(setup, true)
	}
	if p.init.AgentCapabilities.CanClose() {
		_ = p.p.CloseSession(ctx, setup.SessionID)
	}
	return nil
}

// setConfig sets a config option of the session, keeping the options the
// agent says it has then.
func (a *Agent) setConfig(ctx context.Context, p *proc, id, what, configID, value string) ([]acp.ConfigOption, error) {
	opts, err := p.p.SetConfigOption(ctx, id, configID, value)
	if err != nil {
		return nil, fmt.Errorf("%s could not select %s %q: %w", a.cfg.Name, what, value, err)
	}
	p.open.setConfig(id, opts)
	if a.Config != nil {
		a.Config(opts)
	}
	return opts, nil
}

// blocks are the prompt as the agent takes it, and as its transcript
// keeps it: pictures given as such where the agent takes them, within
// maxImages, and other files told by their paths.
func (a *Agent) blocks(p *proc, prompt app.Prompt) ([]acp.ContentBlock, line) {
	user := line{ID: newID(), At: now(), Kind: lineUser}
	var images []acp.ContentBlock
	given := map[string]bool{}
	if p.init.AgentCapabilities.PromptCapabilities.Image {
		budget := maxImages
		for _, f := range prompt.Files {
			if !picture(f.MediaType) || f.Size > int64(budget) {
				continue
			}
			b, err := os.ReadFile(f.Path)
			if err != nil || len(b) > budget {
				continue
			}
			budget -= len(b)
			given[f.Path] = true
			images = append(images, acp.ContentBlock{Type: "image", MimeType: f.MediaType, Data: base64.StdEncoding.EncodeToString(b)})
			user.Images = append(user.Images, image{MimeType: f.MediaType, Data: b})
		}
	}
	user.Text = prompt.Told(func(f app.File) bool { return given[f.Path] })
	blocks := append([]acp.ContentBlock{{Type: "text", Text: user.Text}}, images...)
	return blocks, user
}

func picture(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// failed is a call's error, or how the program ended where it did.
func (a *Agent) failed(p *proc, err error) error {
	select {
	case <-p.p.Done():
	default:
		return err
	}
	select {
	case <-p.p.Exited():
	case <-time.After(time.Second):
	}
	return fmt.Errorf("%s: %w", a.cfg.Name, p.p.Err())
}

// lazyFile appends to the file at path, opened at its first write, so
// that a transcript a load fills is not there before it.
type lazyFile struct {
	path string
	f    *os.File
}

func (l *lazyFile) Write(b []byte) (int, error) {
	if l.f == nil {
		f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			return 0, err
		}
		l.f = f
	}
	return l.f.Write(b)
}

func (l *lazyFile) Close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}
