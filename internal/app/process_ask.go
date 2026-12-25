package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
)

// processProviderAsk bounds asking an agent which provider a session's
// process was started with, which the single step loop waits on, as for
// holdsAsk: the agent answers from what it knows.
const processProviderAsk = 500 * time.Millisecond

// errAskProcess rolls back a store transaction that needs to know which
// provider a session's process runs with: writes wait on each other, so
// the agent is asked outside, and the transaction run again with its
// answer.
var errAskProcess = errors.New("app: asking which provider a process runs with")

// processAsk is which provider session id's process was started with,
// as its agent answered, or is to be asked.
type processAsk struct {
	id    string
	agent Agent
	// asked says provider and known are the answer.
	asked    bool
	provider string
	known    bool
}

// ask puts k to its agent, within processProviderAsk; the caller holds no
// store transaction.
func (k *processAsk) ask() {
	k.provider, k.known = processRunsOn(k.agent, k.id)
	k.asked = true
}

// processRunsOn is the provider id the agent says session id's process
// was started with, if it says.
func processRunsOn(agent Agent, id string) (string, bool) {
	r, ok := as[Running](agent)
	if !ok {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), processProviderAsk)
	defer cancel()
	got, err := r.Processes(ctx)
	if err != nil {
		slog.Warn("agent processes unknown; turn counted on the session's provider", "session", id, "err", err)
		return "", false
	}
	p, ok := got[id]
	return p.Provider, ok && p.ProviderKnown
}

// updateFollowing is updateAsking, with what fn asks of an agent's
// processes through a processAsk answered outside the store.
func (a *App) updateFollowing(ctx context.Context, id string, fn func(tx state.Tx, ask **heldAsk, procs **processAsk) error) error {
	var procs *processAsk
	for {
		err := a.updateAsking(ctx, id, func(tx state.Tx, ask **heldAsk) error { return fn(tx, ask, &procs) })
		if !errors.Is(err, errAskProcess) {
			return err
		}
		procs.ask()
	}
}
