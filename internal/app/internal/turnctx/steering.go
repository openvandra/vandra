// Package turnctx carries turn-local signals between the Node and its plugin client.
package turnctx

import "context"

type failureKey struct{}

// WithSteeringFailure gives a turn a second signal. The first cancellation
// cause cannot be replaced if the user stops the turn before delivery fails.
func WithSteeringFailure(ctx context.Context) (context.Context, context.CancelFunc) {
	failure, fail := context.WithCancel(context.Background())
	return context.WithValue(ctx, failureKey{}, failure), fail
}

// SteeringFailure ends only when the Node can no longer confirm delivery.
func SteeringFailure(ctx context.Context) context.Context {
	if failure, ok := ctx.Value(failureKey{}).(context.Context); ok {
		return failure
	}
	return context.Background()
}
