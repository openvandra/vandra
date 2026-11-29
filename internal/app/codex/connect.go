package codex

import "context"

// dialLocal connects to the app-server daemon of Home, starting it unless
// it runs. The daemon outlives the Node, and its turns with it. A private
// Node's app-server is its own process instead, whose turns end with it.
func (a *Agent) dialLocal(ctx context.Context) (wire, error) {
	if a.Private {
		return a.startServerProcess()
	}
	socket, err := a.startDaemon(ctx)
	if err != nil {
		return nil, err
	}
	return dialSocket(ctx, socket)
}
