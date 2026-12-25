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

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/agentplugin"
	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	// cancelWait is how long a turn has to end once it is stopped.
	cancelWait = 30 * time.Second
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

// ErrFailed says a check failed, as the report tells.
var ErrFailed = errors.New("the plugin did not pass")

// Run checks the plugin, reporting each step to w. It runs three turns of
// the agent.
func Run(ctx context.Context, o Options, w io.Writer) error {
	for _, dir := range []*string{&o.Dir, &o.Cwd} {
		if *dir != "" {
			// A Node gives absolute ones, that are there.
			abs, err := filepath.Abs(*dir)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(abs, 0o700); err != nil {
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
	r := &report{w: w, lost: func() error { return nil }}
	p, err := agentplugin.Start(ctx, "plugin", o.Argv, agentplugin.Init{Dir: o.Dir})
	if err != nil {
		r.fail("start", "%v", err)
		return ErrFailed
	}
	r.ok("start", "speaks protocol %d", agentplugin.Protocol)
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
	c.declared(ctx)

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
	if c.cancel(ctx, s) && ok {
		if lines, ok = c.grown(ctx, "cancel", lines, s); ok {
			c.r.ok("cancel", "the transcript still reads, now %d lines", len(lines))
		}
	}
	c.history(ctx, s)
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

// declared asks for what the plugin says it can tell of itself.
func (c *check) declared(ctx context.Context) {
	ask := func(step string, t reflect.Type, call func(context.Context) (string, error)) {
		if !c.p.Declares(t) {
			c.r.skip(step, "not declared")
			return
		}
		ctx, done := context.WithTimeout(ctx, c.o.Timeout)
		defer done()
		if said, err := call(ctx); err != nil {
			c.r.fail(step, "%v", err)
		} else {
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

// wait waits for a turn to end, for a while longer once ctx has.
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
		c.r.skip("cancel", "the turn was over before it could be stopped (%v); try a longer --prompt", err)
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
	ctx, stop := context.WithTimeout(ctx, c.o.Timeout)
	defer stop()
	past, err := c.p.History(ctx, listed)
	switch {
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
