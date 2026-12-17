package app

import "context"

type callKey struct{}

// WithCall is ctx for running one of a turn's Tools for the agent's tool
// call id, as its ToolCall names it.
func WithCall(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callKey{}, id)
}

// CallOf is the id of the agent's tool call ctx runs a Tool for; "" where
// the agent did not say.
func CallOf(ctx context.Context) string {
	id, _ := ctx.Value(callKey{}).(string)
	return id
}

type turnKey struct{}

// withTurn is ctx for running a Tool in the turn whose id is id.
func withTurn(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, turnKey{}, id)
}

// turnOf is the id of the turn ctx runs a Tool in.
func turnOf(ctx context.Context) string {
	id, _ := ctx.Value(turnKey{}).(string)
	return id
}
