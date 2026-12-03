package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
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
	srv, err := state.Open(context.Background(), state.Options{
		Store:        store,
		Collections:  a.Collections(),
		OnRefused:    a.GuestRefused,
		Authorize:    a.Authorize,
		OnSubscribed: a.GuestSubscribed,
	})
	if err != nil {
		panic(err)
	}
	if err := a.Register(srv); err != nil {
		panic(err)
	}
	return srv
}
