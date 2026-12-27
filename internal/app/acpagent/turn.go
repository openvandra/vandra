package acpagent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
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
	if s.Provider != nil && !a.cfg.AllowProvider {
		return fmt.Errorf("%s runs only on its own configuration", a.cfg.Name)
	}
	if s.ForkFrom != "" {
		return fmt.Errorf("%s cannot copy a session", a.cfg.Name)
	}
	defer a.enterTurn()()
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
	id, err := a.open(ctx, p, s, out, rec, compact)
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
func (a *Agent) open(ctx context.Context, p *proc, s app.SessionRef, out app.Output, held sink, compact bool) (string, error) {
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
	session := p.open.get(s.Native)
	if session == nil {
		setup, err := a.reopen(ctx, p, s, held)
		if err != nil {
			return "", err
		}
		session = a.opened(p, s.Native, setup, false)
		if a.CheckResumedModel {
			session.resumedOptions = setup.ConfigOptions
		}
	}
	if compact || session.resumedOptions == nil {
		return s.Native, nil
	}
	opts := session.resumedOptions
	session.resumedOptions = nil
	if s.Model == "" || s.CustomModel {
		return s.Native, nil
	}
	named, listed := modelChoices(opts, a.ModelOption, s.Model)
	if named && !listed {
		// A retry must check again, including after an explicit refresh.
		// Finish closing before a retry can reopen the same native session.
		p.open.mu.Lock()
		p.open.remove(s.Native)
		p.open.mu.Unlock()
		if p.init.AgentCapabilities.CanClose() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
			defer cancel()
			_ = p.p.CloseSession(closeCtx, s.Native)
		}
		return "", app.ErrModelUnavailable
	}
	return s.Native, nil
}

// Only a named list is evidence against a saved choice. Current can be stale.
func modelChoices(opts []acp.ConfigOption, name, model string) (named, listed bool) {
	if name == "" {
		return false, false
	}
	for _, opt := range opts {
		if opt.ID != name && opt.Category != name {
			continue
		}
		for _, v := range opt.Options {
			if v.Value == "" {
				continue
			}
			if model == "" || v.Value == model {
				return true, v.Value == model
			}
			named = true
		}
	}
	return named, false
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

func (a *Agent) opened(p *proc, id string, setup acp.SessionSetup, fresh bool) *openSession {
	if a.Setup != nil {
		a.Setup(setup, fresh)
	}
	session, pushed := p.open.add(id, setup, a.ModeFallback, a.ModelOption)
	if fresh {
		a.noteFreshDefaultEffort(setup.ConfigOptions)
		if model, effort, ok := p.open.noteDefaultEffort(id, a.ModelOption, a.EffortOption, setup.ConfigOptions); ok {
			a.rememberDefaultEffort(model, effort)
		}
	} else {
		// A resumed session may already carry a non-default effort.
		p.open.markEffortDirty(id)
	}
	p.closeLater(pushed)
	return session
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
		if err := p.applyMode(ctx, id, mode); err != nil {
			return err
		}
	} else if s.Permission != "" && s.Permission != defaultLevel {
		return fmt.Errorf("%s has no level %q", a.cfg.Name, s.Permission)
	}
	if err := out.Applied(); err != nil {
		return err
	}
	resuming := a.CheckResumedModel && s.Native != "" && s.Model != "" && s.Effort == ""
	sameModel := false
	if resuming {
		// Check before applyModel clears a failed switch or asks a
		// taken-over session to confirm its model.
		_, current := p.open.optionID(id, a.ModelOption)
		sameModel = current == s.Model && !p.open.isModelUncertain(id)
	}
	if err := a.applyModel(ctx, p, id, s.Cwd, s.Model); err != nil {
		return err
	}
	if s.Effort == "" {
		if a.EffortOption == "" {
			return nil
		}
		curModel := ""
		if a.ModelOption != "" {
			_, curModel = p.open.optionID(id, a.ModelOption)
		}
		effortUncertain := p.open.isEffortUncertain(id, curModel)
		noChoices := resuming && p.open.currentWithoutChoices(id, a.ModelOption, s.Model)
		canKeepEffort := sameModel && !effortUncertain
		if noChoices && canKeepEffort && !s.ResetEffort {
			return nil
		}
		if !p.open.offers(id, a.EffortOption) && !effortUncertain {
			return nil
		}
		configID, cur := p.open.optionID(id, a.EffortOption)
		def, ok := p.open.defaultEffort(id, curModel)
		if !ok {
			def, ok = a.defaultEffortFor(curModel)
		}
		if noChoices && (!ok || def == "") {
			if canKeepEffort {
				return nil
			}
			// The model is now confirmed, but its reply may still echo
			// the previous effort. A retry must not accept that value.
			p.open.markEffortUncertain(id, curModel)
			return app.ErrEffortRequired
		}
		if !ok {
			var err error
			def, err = a.learnDefaultEffort(ctx, p, s.Cwd, curModel)
			if err != nil {
				return fmt.Errorf("%s: learning default effort for %q: %w", a.cfg.Name, curModel, err)
			}
		}
		if def == "" {
			if cur == "" && !effortUncertain {
				return nil
			}
			return fmt.Errorf("%s does not say which effort is the default for model %q, so the session cannot be returned to it; choose an effort", a.cfg.Name, curModel)
		}
		if cur == def && !effortUncertain {
			return nil
		}
		if _, err := a.setConfig(ctx, p, id, "effort", configID, a.EffortOption, def, curModel); err != nil {
			return err
		}
		return nil
	}
	if a.EffortOption == "" {
		return fmt.Errorf("%s offers no choice of effort", a.cfg.Name)
	}
	curModel := ""
	if a.ModelOption != "" {
		_, curModel = p.open.optionID(id, a.ModelOption)
	}
	// Resolved after the model is: a model can offer its levels under an
	// option of its own.
	configID, cur := p.open.optionID(id, a.EffortOption)
	p.open.markEffortDirty(id)
	if cur == s.Effort && !p.open.isEffortUncertain(id, curModel) {
		return nil
	}
	if _, err := a.setConfig(ctx, p, id, "effort", configID, a.EffortOption, s.Effort, curModel); err != nil {
		return err
	}
	return nil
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
		if a.DefaultModel == nil || (!p.open.offers(id, a.ModelOption) && !p.open.isModelUncertain(id)) {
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
	if a.CheckResumedModel {
		p.open.doubtKept(id)
	}
	configID, cur := p.open.optionID(id, a.ModelOption)
	if cur == model && !p.open.isModelUncertain(id) {
		return nil
	}
	opts, err := a.setConfig(ctx, p, id, "model", configID, a.ModelOption, model, "")
	if err != nil {
		return err
	}
	if a.EffortOption != "" {
		if _, _, hasEffort := optionValue(opts, a.EffortOption); !hasEffort {
			if def, ok := p.open.defaultEffort(id, model); ok && def != "" {
				p.open.markEffortUncertain(id, model)
			} else if def, ok := a.defaultEffortFor(model); ok && def != "" {
				p.open.markEffortUncertain(id, model)
			}
		}
	}
	if m, effort, ok := p.open.noteDefaultEffort(id, a.ModelOption, a.EffortOption, opts); ok {
		a.rememberDefaultEffort(m, effort)
	}
	return nil
}

func optionValue(opts []acp.ConfigOption, name string) (configID, cur string, ok bool) {
	if name == "" {
		return "", "", false
	}
	for _, o := range opts {
		if o.Category == name || o.ID == name {
			return o.ID, o.Current(), true
		}
	}
	return "", "", false
}

func (a *Agent) noteFreshDefaultEffort(opts []acp.ConfigOption) {
	if a.EffortOption == "" {
		return
	}
	_, model, _ := optionValue(opts, a.ModelOption)
	_, effort, hasEffort := optionValue(opts, a.EffortOption)
	a.defEffortsMu.Lock()
	if !hasEffort {
		a.defEfforts = map[string]string{}
		a.defEffortsKnown = map[string]bool{model: true, "": true}
	} else {
		if a.defEfforts == nil {
			a.defEfforts = map[string]string{}
		}
		if a.defEffortsKnown == nil {
			a.defEffortsKnown = map[string]bool{}
		}
		a.defEfforts[model] = effort
		a.defEfforts[""] = effort
		a.defEffortsKnown[model] = true
		a.defEffortsKnown[""] = true
	}
	a.defEffortsMu.Unlock()
}

func (a *Agent) defaultEffortFor(model string) (string, bool) {
	if a.DefaultEffort != nil {
		if def, ok := a.DefaultEffort(model); ok {
			return def, true
		}
	}
	a.defEffortsMu.Lock()
	defer a.defEffortsMu.Unlock()
	if a.defEffortsKnown[model] {
		return a.defEfforts[model], true
	}
	return "", false
}

func (a *Agent) rememberDefaultEffort(model, effort string) {
	a.defEffortsMu.Lock()
	if a.defEfforts == nil {
		a.defEfforts = map[string]string{}
	}
	if a.defEffortsKnown == nil {
		a.defEffortsKnown = map[string]bool{}
	}
	a.defEfforts[model] = effort
	a.defEffortsKnown[model] = true
	a.defEffortsMu.Unlock()
	if a.KeepDefaultEffort != nil {
		a.KeepDefaultEffort(model, effort)
	}
}

// learnDefaultEffort observes model's default effort using one clean probe
// session, coalescing concurrent cold-cache probes for the same model.
func (a *Agent) learnDefaultEffort(ctx context.Context, p *proc, cwd, model string) (string, error) {
	for {
		if def, ok := a.defaultEffortFor(model); ok {
			return def, nil
		}
		a.defEffortsMu.Lock()
		if a.defEffortsKnown[model] {
			def := a.defEfforts[model]
			a.defEffortsMu.Unlock()
			return def, nil
		}
		if flight := a.probeFlight[model]; flight != nil {
			a.defEffortsMu.Unlock()
			select {
			case <-flight.done:
				if flight.err != nil && ctx.Err() == nil && (errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded)) {
					continue
				}
				return flight.effort, flight.err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		flight := &effortProbe{done: make(chan struct{})}
		if a.probeFlight == nil {
			a.probeFlight = map[string]*effortProbe{}
		}
		a.probeFlight[model] = flight
		a.defEffortsMu.Unlock()

		effort, err := a.probeDefaultEffort(ctx, p, cwd, model)
		flight.effort, flight.err = effort, err
		a.defEffortsMu.Lock()
		delete(a.probeFlight, model)
		a.defEffortsMu.Unlock()
		close(flight.done)
		return effort, err
	}
}

// probeDefaultEffort opens one clean temporary session to observe model's
// default effort (switching the temporary session to model if needed) and
// caches the result only after confirming the probe session is on model.
func (a *Agent) probeDefaultEffort(ctx context.Context, p *proc, cwd, model string) (string, error) {
	setup, err := p.p.NewSession(ctx, cwd)
	if err != nil {
		return "", err
	}
	defer p.closeLater(setup.SessionID)
	if model == "" {
		if a.Setup != nil {
			a.Setup(setup, true)
		}
		a.noteFreshDefaultEffort(setup.ConfigOptions)
		_, startEffort, _ := optionValue(setup.ConfigOptions, a.EffortOption)
		a.rememberDefaultEffort("", startEffort)
		return startEffort, nil
	}
	modelCfgID, startModel, hasModel := optionValue(setup.ConfigOptions, a.ModelOption)
	if !hasModel {
		return "", fmt.Errorf("%s probe session did not report model option %q", a.cfg.Name, a.ModelOption)
	}
	if startModel == model {
		if a.Setup != nil {
			a.Setup(setup, true)
		}
		a.noteFreshDefaultEffort(setup.ConfigOptions)
		_, startEffort, _ := optionValue(setup.ConfigOptions, a.EffortOption)
		a.rememberDefaultEffort(model, startEffort)
		return startEffort, nil
	}
	opts, err := p.p.SetConfigOption(ctx, setup.SessionID, modelCfgID, model)
	if err != nil {
		return "", err
	}
	_, nowModel, ok := optionValue(opts, a.ModelOption)
	if !ok {
		return "", fmt.Errorf("%s probe session did not report model option %q after switching to %q", a.cfg.Name, a.ModelOption, model)
	}
	if nowModel != model {
		return "", fmt.Errorf("%s did not switch probe session to model %q: it runs %q", a.cfg.Name, model, nowModel)
	}
	if a.Setup != nil {
		a.Setup(setup, true)
	}
	a.noteFreshDefaultEffort(setup.ConfigOptions)
	_, probedEffort, _ := optionValue(opts, a.EffortOption)
	a.rememberDefaultEffort(model, probedEffort)
	return probedEffort, nil
}

// learnDefault opens an empty session, sending it no prompt, for Setup
// to learn from it the model a new session starts on, and closes it.
func (a *Agent) learnDefault(ctx context.Context, p *proc, cwd string) error {
	setup, err := p.p.NewSession(ctx, cwd)
	if err != nil {
		return err
	}
	defer p.closeLater(setup.SessionID)
	if a.Setup != nil {
		a.Setup(setup, true)
	}
	a.noteFreshDefaultEffort(setup.ConfigOptions)
	return nil
}

// setConfig sets a config option of the session, verifies the agent reports
// optionName with the requested value, and only then updates open config state.
// On any failure the option (scoped by modelScope for effort) is marked
// uncertain so later turns cannot skip re-applying it based on a stale value.
func (a *Agent) setConfig(ctx context.Context, p *proc, id, what, configID, optionName, value, modelScope string) ([]acp.ConfigOption, error) {
	mark := func() {
		if what == "model" {
			p.open.markModelUncertain(id)
		} else {
			p.open.markEffortUncertain(id, modelScope)
		}
	}
	opts, err := p.p.SetConfigOption(ctx, id, configID, value)
	if err != nil {
		mark()
		return nil, fmt.Errorf("%s could not select %s %q: %w", a.cfg.Name, what, value, err)
	}
	_, now, ok := optionValue(opts, optionName)
	if !ok {
		mark()
		return nil, fmt.Errorf("%s did not confirm %s %q: option %q missing", a.cfg.Name, what, value, optionName)
	}
	if now != value {
		mark()
		return nil, fmt.Errorf("%s did not switch to %s %q: it runs %q", a.cfg.Name, what, value, now)
	}
	p.open.setConfig(id, opts, a.ModelOption)
	if what == "model" {
		p.open.clearModelUncertain(id)
	} else {
		p.open.clearEffortUncertain(id, modelScope)
	}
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
