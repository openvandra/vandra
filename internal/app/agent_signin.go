package app

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// SignIner is an agent that can sign its own configuration in by its
// vendor's device flow, run headless on the Node.
type SignIner interface {
	// SignIn runs the vendor's login until it ends or ctx does, telling
	// challenge the page and one-time code it prints, and nothing else of
	// what it prints. problem says why it did not sign in, if it did not.
	SignIn(ctx context.Context, challenge func(SignInChallenge) error) (signedIn bool, problem string, err error)
}

// SignInChallenge is what a person opens and enters to sign an agent in.
type SignInChallenge struct {
	// URL is the vendor's page, https only; Code the one-time code to
	// enter there, empty if none.
	URL, Code string
	// Expires is when the code stops working; zero if not known.
	Expires time.Time
}

// Bounds on what a sign-in relays.
const (
	maxSignInURL  = 2048
	maxSignInCode = 64
)

// SignIn runs agent's own sign-in for the device that asked, sending it
// the page and code, and then how it ended, once the agent's account was
// asked again. Nothing of it is kept: not in a row, a log or memory once
// it returns. One agent signs in once at a time.
func (m *manager) SignIn(ctx context.Context, _ Origin, in *apppb.AgentSignIn, send func(*apppb.AgentSignInEvent) error) error {
	id := in.GetAgent()
	// Held for the whole sign-in, as a turn holds it: an update waits for
	// it to end, and it waits for an update under way.
	l, err := m.a.gens.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer l.release()
	gen := l.generation
	si, ok := as[SignIner](gen.Agent)
	if !ok {
		return &state.Rejection{Code: "unsupported", Message: "agent " + id + " signs in with its own command on the Node"}
	}
	m.mu.Lock()
	if m.signing[id] {
		m.mu.Unlock()
		return &state.Rejection{Code: "busy", Message: "agent " + id + " is signing in already"}
	}
	m.signing[id] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.signing, id)
		m.mu.Unlock()
	}()
	signedIn, problem, err := si.SignIn(ctx, func(c SignInChallenge) error {
		u, perr := url.Parse(c.URL)
		if perr != nil || u.Scheme != "https" || u.Host == "" || len(c.URL) > maxSignInURL || len(c.Code) > maxSignInCode {
			return errors.New("the agent gave no page to sign in on")
		}
		ch := &apppb.AgentSignInChallenge{Url: c.URL, Code: c.Code}
		if !c.Expires.IsZero() {
			ch.ExpiresMs = c.Expires.UnixMilli()
		}
		return send(&apppb.AgentSignInEvent{Event: &apppb.AgentSignInEvent_Challenge{Challenge: ch}})
	})
	if ctx.Err() != nil {
		// The device went away; the sign-in ended with it.
		return nil
	}
	if err != nil {
		signedIn, problem = false, truncate(err.Error(), maxModelText)
	}
	if _, ok := as[Accounted](gen.Agent); ok {
		m.a.mu.Lock()
		run := m.a.runCtx
		m.a.mu.Unlock()
		var stopped <-chan struct{}
		if run != nil {
			stopped = run.Done()
		}
		// Its own account is asked next, ahead of the other agents queued.
		select {
		case <-m.a.queueAccountProbeAhead(id):
		case <-ctx.Done():
			return nil
		case <-stopped:
			return nil
		}
	}
	return send(&apppb.AgentSignInEvent{Event: &apppb.AgentSignInEvent_Done{Done: &apppb.AgentSignInDone{SignedIn: signedIn, Problem: truncate(problem, maxModelText)}}})
}
