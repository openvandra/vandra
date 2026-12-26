package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
)

// memStore is an empty in-memory store for tests.
func memStore() *state.MemStore {
	s, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		panic(err)
	}
	return s
}

// openState opens a State over store and wires a's handlers onto it, as a
// Node does at startup.
func openState(a *App, store state.Store) *state.State {
	if results, ok := store.(state.ResultStore); ok {
		a.CommandResult = results.OutcomeResult
	}
	srv, err := state.Open(context.Background(), state.Options{
		Store:        store,
		Limits:       Limits(),
		QueryTimeout: QueryTimeout,
		Collections:  a.Collections(),
		Feeds:        a.Feeds(),
		OnRefused:    a.GuestRefused,
		OnSubscribed: a.GuestSubscribed,
		Authorize:    a.Authorize,
	})
	if err != nil {
		panic(err)
	}
	if err := a.Register(srv); err != nil {
		panic(err)
	}
	return srv
}
