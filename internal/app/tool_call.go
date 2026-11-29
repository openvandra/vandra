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
