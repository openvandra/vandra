package agentplugin

import (
	"context"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/turnctx"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

// writeCancellable inherits the writer slot. At most one frame per
// connection can be draining after its caller has left. The unbuffered
// handoff makes exactly one side responsible for sending cancellation.
func (c *conn) writeCancellable(ctx context.Context, m *message, b []byte) error {
	done := make(chan error)
	drain := make(chan *time.Timer, 1)
	go func() {
		defer func() { <-c.writing }()
		err := c.writePipe(b)
		select {
		case done <- err:
		case timer := <-drain:
			defer timer.Stop()
			if err == nil && m.ID != nil {
				// Keep the cancellation immediately behind the partial
				// request, ahead of the next session's frame.
				params, _ := protojson.Marshal(&apppb.PluginCancel{Id: *m.ID})
				cancel := message{JSONRPC: "2.0", Method: cancelMethod, Params: params}
				frame, _ := cancel.encode()
				_ = c.writePipe(frame)
			}
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		cause := context.Cause(ctx)
		if followsTurn(m.Method) && !errors.Is(cause, app.ErrSteerUnconfirmed) {
			// User cancellation normally waits for the native outcome.
			select {
			case err := <-done:
				return err
			case <-turnctx.SteeringFailure(ctx).Done():
				cause = app.ErrSteerUnconfirmed
			}
		}
		// The per-chunk watchdog catches a stopped reader. Bound the
		// entire remaining drain even if every chunk makes progress.
		drain <- time.AfterFunc(30*time.Second, c.abort)
		return cause
	}
}
