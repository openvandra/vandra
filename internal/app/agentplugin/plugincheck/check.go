// Package plugincheck tries an agent plugin as a Node would use it, with
// no Node running, and says what a Node could not work with.
package plugincheck

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
)

// cancelWait is how long a call has to end once it is given up.
var cancelWait = 30 * time.Second

const (
	// workBefore is how long a turn that shows nothing live is left to
	// work before it is stopped.
	workBefore = 2 * time.Second
	// closeWait is within the time a Node leaves a plugin to end.
	closeWait = 4 * time.Second
	// settle is how long a plugin is watched after a turn for stopping, or
	// for writing what is not the protocol.
	settle = 200 * time.Millisecond
	// listed bounds the history asked for.
	listed = 100
)

// Options say what to check and how.
type Options struct {
	// Argv is the command that runs the plugin.
	Argv []string
	// Dir is the directory the plugin may keep files in, and Cwd the one
	// its sessions work in; a temporary one each if empty.
	Dir, Cwd string
	// Prompt is what each turn is sent.
	Prompt string
	// Timeout bounds a turn, and each other call.
	Timeout time.Duration
}

// validPNG1x1 is a minimal valid 1x1 transparent PNG used to exercise terminal-put.
var validPNG1x1 = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// ErrFailed says a check failed, as the report tells.
var ErrFailed = errors.New("the plugin did not pass")

// Run checks the plugin, reporting each step to w. It runs three turns of
// the agent.
func Run(ctx context.Context, o Options, w io.Writer) error {
	for _, dir := range []*string{&o.Dir, &o.Cwd} {
		if *dir != "" {
			// A Node gives absolute ones.
			abs, err := filepath.Abs(*dir)
			if err != nil {
				return err
			}
			*dir = abs
			continue
		}
		d, err := os.MkdirTemp("", "vandra-plugin-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(d) }()
		*dir = d
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	if st, err := os.Stat(o.Cwd); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", o.Cwd)
	}
	r := &report{w: w, over: ctx.Err, lost: func() error { return nil }}
	p, err := agentplugin.Start(ctx, "plugin", o.Argv, agentplugin.Init{Dir: o.Dir})
	if err != nil {
		r.fail("start", "%v", err)
		return ErrFailed
	}
	r.ok("start", "speaks protocol %d", agentplugin.Protocol)
	// Interrupted, the check ends the plugin, and with it every call that
	// waits for its answer, whether or not it heeds being given up.
	defer context.AfterFunc(ctx, p.Close)()
	r.lost = p.Lost
	c := &check{p: p, o: o, r: r}
	c.run(ctx)
	c.running(ctx)
	began := time.Now()
	// Closed rather than let go of: nothing is to outlive the check.
	p.Close()
	if took := time.Since(began); took > closeWait {
		// It may have been killed, which is no fault of its own.
		r.lost = func() error { return nil }
		r.fail("stop", `still running %s after its input closed; a Node kills it`, took.Round(time.Second))
	} else if !r.stopped() {
		r.ok("stop", "ended when asked to")
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if r.failed > 0 {
		return ErrFailed
	}
	return nil
}

type check struct {
	p *agentplugin.Plugin
	o Options
	r *report
}

func (c *check) run(ctx context.Context) {
	level, ok := c.permissions()
	if !ok {
		return
	}
	if unknown := c.p.UnknownCapabilities(); len(unknown) > 0 {
		c.r.note("capabilities", "ignored, as no Node knows them: %s", strings.Join(unknown, ", "))
	}
	if !c.declared(ctx) {
		return
	}

	s := app.SessionRef{ID: "check-" + strings.ToLower(rand.Text()[:8]), Cwd: c.o.Cwd, Permission: level}
	out, ok := c.turn(ctx, "turn", s)
	if !ok {
		return
	}
	if out.native == "" {
		c.r.note("turn", `no "output/bind": the Node knows the session by its own id alone`)
	}
	s.Native = out.native
	first, ok := c.transcript(ctx, s)
	if !ok {
		return
	}
	shown(itemsOf(first), c.o.Prompt, out, c.r)

	if out, ok = c.turn(ctx, "next turn", s); !ok {
		return
	}
	s.Native = out.native
	lines, ok := c.grown(ctx, "next turn", first, s)
	switch {
	case !ok:
	case len(lines) == len(first):
		c.r.fail("next turn", "added nothing to the transcript")
	default:
		c.r.ok("next turn", "goes on in the same transcript")
	}
	// A turn that was stopped leaves more lines than a stream has room for
	// at once, even where an agent writes only one for each message.
	if !c.cancel(ctx, s) {
		return
	}
	if ok {
		if lines, ok = c.grown(ctx, "cancel", lines, s); ok {
			c.r.ok("cancel", "the transcript still reads, now %d lines", len(lines))
		}
	}
	c.history(ctx, s)
	c.terminalStream(ctx, s)
}

func (c *check) terminalStream(ctx context.Context, s app.SessionRef) {
	if !c.p.Declares(reflect.TypeFor[app.TerminalStreamer]()) {
		c.r.skip("terminal_stream", "not declared")
		return
	}
	streamCtx, cancel := context.WithTimeout(ctx, c.o.Timeout)
	defer cancel()
	stream, err := c.p.OpenTerminal(streamCtx, s, app.TerminalOpenOptions{Cols: 80, Rows: 24})
	if err != nil {
		c.r.fail("terminal_stream", "open failed: %v", err)
		return
	}
	defer func() { _ = stream.Close() }()
	seen := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- stream.Stream(streamCtx, func(_ app.TerminalScreen) error {
			select {
			case seen <- struct{}{}:
			default:
			}
			return nil
		})
	}()
	select {
	case <-seen:
	case err := <-done:
		if err != nil {
			c.r.fail("terminal_stream", "ended before sending a screen: %v", err)
		} else {
			c.r.fail("terminal_stream", "ended before sending a screen")
		}
		return
	case <-streamCtx.Done():
		c.r.fail("terminal_stream", "no screen within %s", c.o.Timeout)
		return
	}
	callOp := func(what string, do func(context.Context) error) bool {
		err, over := c.call(streamCtx, do)
		switch {
		case !over:
			c.r.fail("terminal_stream", "%s not answered after %s, nor once given up", what, c.o.Timeout)
			return false
		case err != nil:
			c.r.fail("terminal_stream", "%s failed: %v", what, err)
			return false
		}
		return true
	}
	if !callOp("resize", func(ctx context.Context) error { return stream.Resize(ctx, 100, 30, true) }) {
		return
	}
	if !callOp("focus", func(ctx context.Context) error { return stream.Focus(ctx, true) }) {
		return
	}
	if !callOp("facts", func(ctx context.Context) error {
		return stream.UpdateFacts(ctx, app.TerminalFacts{
			Display: app.TerminalDisplay{FG: "#e6e6e6", BG: "#1a1a1a", Cursor: "#e6e6e6", CellWidth: 8, CellHeight: 16},
			Cols:    100,
			Rows:    30,
		})
	}) {
		return
	}
	putDir, err := os.MkdirTemp("", "vandra-plugincheck-put-")
	if err != nil {
		c.r.fail("terminal_stream", "create put temp dir: %v", err)
		return
	}
	defer func() { _ = os.RemoveAll(putDir) }()
	putPath := filepath.Join(putDir, "shot.png")
	if err := os.WriteFile(putPath, validPNG1x1, 0o600); err != nil {
		c.r.fail("terminal_stream", "write put fixture: %v", err)
		return
	}
	if !callOp("put", func(ctx context.Context) error {
		return stream.PutFile(ctx, app.File{
			Path:      putPath,
			Name:      "shot.png",
			MediaType: "image/png",
			Size:      int64(len(validPNG1x1)),
		})
	}) {
		return
	}
	if !callOp("release", func(ctx context.Context) error { return stream.ReleaseSize(ctx) }) {
		return
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			c.r.fail("terminal_stream", "detach failed: %v", err)
			return
		}
		c.r.ok("terminal_stream", "attached, resized, released, and detached cleanly")
	case <-time.After(cancelWait):
		c.r.fail("terminal_stream", "did not detach within %s after cancel", cancelWait)
	}
}

// running watches the plugin a little longer for stopping by itself, and
// reports whether it goes on.
func (c *check) running(ctx context.Context) bool {
	select {
	case <-time.After(settle):
	case <-ctx.Done():
	}
	return !c.r.stopped()
}

func (c *check) permissions() (string, bool) {
	levels := c.p.Permissions()
	if len(levels) == 0 {
		c.r.fail("permissions", "none; a session runs at one, so there must be a level")
		return "", false
	}
	level := levels[0].GetId()
	names := make([]string, 0, len(levels))
	for _, l := range levels {
		if l.GetId() == "" || slices.Contains(names, l.GetId()) {
			c.r.fail("permissions", "each level needs an id of its own: %q", l.GetId())
			return "", false
		}
		if l.GetDefault() {
			level = l.GetId()
		}
		names = append(names, l.GetId())
	}
	c.r.ok("permissions", "%s; new sessions run at %s", strings.Join(names, ", "), level)
	return level, true
}

// declared asks for what the plugin says it can tell of itself, and reports
// whether it always answered.
func (c *check) declared(ctx context.Context) bool {
	answers := true
	ask := func(step string, t reflect.Type, call func(context.Context) (string, error)) {
		if !answers {
			return
		}
		if !c.p.Declares(t) {
			c.r.skip(step, "not declared")
			return
		}
		var said string
		err, over := c.call(ctx, func(ctx context.Context) (err error) {
			said, err = call(ctx)
			return err
		})
		switch {
		case !over:
			answers = false
			c.r.fail(step, "not answered after %s, nor once given up", c.o.Timeout)
		case errors.Is(err, app.ErrSignedOut):
			c.r.note(step, "signed out: %v", err)
		case err != nil:
			c.r.fail(step, "%v", err)
		default:
			c.r.ok(step, "%s", said)
		}
	}
	ask("models", reflect.TypeFor[app.Modeled](), func(ctx context.Context) (string, error) {
		models, err := c.p.Models(ctx)
		if slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() == "" }) {
			err = cmp.Or(err, errors.New("one has no id"))
		}
		return fmt.Sprintf("%d", len(models)), err
	})
	ask("commands", reflect.TypeFor[app.Commanded](), func(ctx context.Context) (string, error) {
		commands, err := c.p.Commands(ctx)
		return fmt.Sprintf("%d", len(commands)), err
	})
	ask("account", reflect.TypeFor[app.Accounted](), func(ctx context.Context) (string, error) {
		_, _, err := c.p.Account(ctx)
		return "answered", err
	})
	return answers
}

// call makes a call of the plugin's within the time for one, and reports
// whether it was answered, if only once given up.
func (c *check) call(ctx context.Context, do func(context.Context) error) (error, bool) {
	ctx, stop := context.WithTimeout(ctx, c.o.Timeout)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- do(ctx) }()
	return c.wait(ctx, ended)
}

// start runs a turn of s, whose end is told on the channel returned.
func (c *check) start(ctx context.Context, s app.SessionRef) (*output, <-chan error) {
	s.Turn = "turn-" + strings.ToLower(rand.Text()[:8])
	out := newOutput(s.Native)
	ended := make(chan error, 1)
	go func() { ended <- c.p.Turn(ctx, s, app.Prompt{Text: c.o.Prompt}, out) }()
	return out, ended
}

// turn runs a turn of s to its end.
func (c *check) turn(ctx context.Context, step string, s app.SessionRef) (*output, bool) {
	ctx, stop := context.WithTimeout(ctx, c.o.Timeout)
	defer stop()
	began := time.Now()
	out, ended := c.start(ctx, s)
	err, over := c.wait(ctx, ended)
	switch {
	case !over:
		c.r.fail(step, "not over after %s, nor once stopped", c.o.Timeout)
		return nil, false
	case ctx.Err() != nil:
		c.r.fail(step, "not over after %s", c.o.Timeout)
		return nil, false
	case errors.Is(err, app.ErrTurnStopped):
		c.r.note(step, `answered "turn_stopped": a Node takes the turn for one the user ended`)
	case err != nil:
		c.r.fail(step, "%v", err)
		return nil, false
	}
	out.mu.Lock()
	defer out.mu.Unlock()
	c.r.ok(step, "over in %s, %d live updates", time.Since(began).Round(time.Millisecond), out.updates)
	if out.nameless {
		c.r.fail("live", "an item has no id")
	}
	if out.asked > 0 {
		c.r.note(step, "asked the user %d times, and was refused", out.asked)
	}
	return out, c.running(ctx)
}

// wait waits for a call to end, for a while longer once ctx has.
func (c *check) wait(ctx context.Context, ended <-chan error) (error, bool) {
	select {
	case err := <-ended:
		return err, true
	case <-ctx.Done():
	}
	select {
	case err := <-ended:
		return err, true
	case <-time.After(cancelWait):
		return nil, false
	}
}

// grown checks that a turn left the lines there were before and reads as
// they did, those it added too.
func (c *check) grown(ctx context.Context, step string, before []app.LineRead, s app.SessionRef) ([]app.LineRead, bool) {
	t := c.p.Transcript(s)
	data, err := wholeLines(t.Path)
	if err != nil {
		c.r.fail(step, "%v", err)
		return nil, false
	}
	lines, err := readWhole(c.p, t.Path, int64(len(data)))
	if err != nil {
		c.r.fail(step, "%v", err)
		return nil, false
	}
	if len(lines) < len(before) || same(before, lines[:len(before)]) != nil {
		c.r.fail(step, "the transcript no longer begins with the items of the turn before")
		return nil, false
	}
	return lines, c.parts(ctx, t.Path, lines, len(before))
}

// cancel stops a turn on its way, as a person does, and reports whether it
// is over.
func (c *check) cancel(ctx context.Context, s app.SessionRef) bool {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	out, ended := c.start(ctx, s)
	select {
	case <-out.begun:
	case <-time.After(workBefore):
	case err := <-ended:
		if err != nil && !errors.Is(err, app.ErrTurnStopped) {
			c.r.fail("cancel", "the turn failed before it was stopped: %v", err)
		} else {
			c.r.skip("cancel", "the turn was over before it could be stopped; try a longer --prompt")
		}
		return true
	}
	began := time.Now()
	stop()
	err, over := c.wait(ctx, ended)
	switch {
	case !over:
		c.r.fail("cancel", "the turn still runs %s after it was stopped", cancelWait)
	case errors.Is(err, agentplugin.ErrStopped):
		c.r.fail("cancel", "the plugin ended with the turn it was to stop")
	case err == nil:
		c.r.note("cancel", "the turn ended as if it had not been stopped")
	case !errors.Is(err, context.Canceled) && !errors.Is(err, app.ErrTurnStopped):
		c.r.note("cancel", `answered with an error of another kind than "canceled": %v`, err)
	default:
		c.r.ok("cancel", "stopped in %s", time.Since(began).Round(time.Millisecond))
	}
	return over
}

func (c *check) history(ctx context.Context, s app.SessionRef) {
	var past []app.Past
	err, over := c.call(ctx, func(ctx context.Context) (err error) {
		past, err = c.p.History(ctx, listed)
		return err
	})
	switch {
	case !over:
		c.r.fail("history", "not answered after %s, nor once given up", c.o.Timeout)
	case err != nil:
		c.r.fail("history", "%v", err)
	case len(past) > listed:
		c.r.fail("history", "listed %d sessions of at most %d", len(past), listed)
	case !slices.ContainsFunc(past, func(p app.Past) bool { return p.Native == s.Native }):
		c.r.note("history", "the session just run is not among the %d listed", len(past))
	default:
		c.r.ok("history", "lists the session")
	}
}
