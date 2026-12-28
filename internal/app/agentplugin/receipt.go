package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// errUnanswered refuses a receipt sent as a notification: its plugin could
// not tell when the Node has confirmed it.
var errUnanswered = errors.New("agentplugin: an execution receipt sent without an id")

// errUnreceipted refuses what a plugin reports of a turn followed again
// before it has shown the turn's execution receipt.
var errUnreceipted = fmt.Errorf("%w: output before the execution receipt", app.ErrReceiptMismatch)

// receiptGate holds back a turn followed again until the plugin answers
// for the execution the turn was acknowledged with. A nil gate admits
// everything.
type receiptGate struct {
	want string

	mu sync.Mutex
	// claimed: the receipt arrived, as want; confirmed: it is kept.
	claimed, confirmed bool
	// refused: the plugin showed another receipt, a malformed or a second
	// one, one the turn would not keep, or reported the turn before its
	// receipt was kept; ended: the call is over. Either holds back all
	// that follows.
	refused, ended bool
}

func (g *receiptGate) refuse() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refused = true
}

// admit lets output other than the receipt through once the receipt is
// kept, and refuses the gate for good otherwise.
func (g *receiptGate) admit() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.confirmed || g.refused || g.ended {
		g.refused = true
		return errUnreceipted
	}
	return nil
}

// claim notes the receipt id arriving: the only one, want, with nothing
// before it.
func (g *receiptGate) claim(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.claimed || g.refused || g.ended || id != g.want {
		g.refused = true
		return app.ErrReceiptMismatch
	}
	g.claimed = true
	return nil
}

// confirm has keep the receipt claimed, letting output through once it is
// kept.
func (g *receiptGate) confirm(keep func() error) error {
	g.mu.Lock()
	if !g.claimed || g.refused || g.ended {
		g.refused = true
		g.mu.Unlock()
		return app.ErrReceiptMismatch
	}
	g.mu.Unlock()
	err := keep()
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil || g.refused || g.ended {
		g.refused = true
		return errors.Join(app.ErrReceiptMismatch, err)
	}
	g.confirmed = true
	return nil
}

// end is what following the turn again came to: never success, nor a
// reason to follow it again, without the turn's receipt, whatever the
// plugin answered; only the Node's own ending of the call stands as it is.
func (g *receiptGate) end(ctx context.Context, err error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ended = true
	switch {
	case g.refused:
		return app.ErrReceiptMismatch
	case g.confirmed:
		return err
	case err != nil && ctx.Err() != nil:
		return err
	}
	return app.ErrReceiptMismatch
}

// arrive settles, as a call is read, which open call its output is for,
// and passes it through that one's gate in the order it was sent: calls
// are answered at once, in any order, too late to tell whether the turn's
// receipt came first, or whether a call opened since had its id.
func (p *Plugin) arrive(method string, params json.RawMessage, answered bool) (handler, error) {
	switch method {
	case "output/sign-in", "output/account-sign-in", "output/bridge", "output/bridge-limits":
		return p.handle, nil
	case "output/terminal":
		return p.arriveTerminalOutput(params)
	}
	if !strings.HasPrefix(method, "output/") {
		return p.handle, nil
	}
	var head apppb.PluginOut
	if err := decode(params, &head); err != nil {
		return nil, err
	}
	v, ok := p.outs.Load(head.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no call open as %q", head.GetOut())
	}
	o := v.(*opened)
	if method == "output/receipt" && !answered {
		o.gate.refuse()
		return nil, errUnanswered
	}
	if err := o.gate.arrive(method, params); err != nil {
		return nil, err
	}
	return func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		return p.output(ctx, o, method, params)
	}, nil
}

// arrive passes output, or claims the receipt, as it is read.
func (g *receiptGate) arrive(method string, params json.RawMessage) error {
	if g == nil {
		return nil
	}
	if method != "output/receipt" {
		return g.admit()
	}
	var in apppb.PluginReceipt
	if err := decode(params, &in); err != nil {
		g.refuse()
		return err
	}
	return g.claim(in.GetReceipt())
}

// receipt takes a turn's execution receipt from the plugin: checked at the
// boundary, held against the one a turn followed again was given, and
// kept by the turn.
func (p *Plugin) receipt(id string, out app.Output, gate *receiptGate) error {
	caps := p.about().GetCapabilities()
	if !slices.Contains(caps, capReattach) || !slices.Contains(caps, capReceipts) {
		gate.refuse()
		return fmt.Errorf("agentplugin: an execution receipt from a plugin without %q and %q", capReattach, capReceipts)
	}
	if !app.ValidReceipt(id) {
		gate.refuse()
		return invalid(errors.New("execution receipt out of form"))
	}
	keep := func() error {
		// One that keeps none leaves the turn without a receipt, never to
		// be followed again on one.
		if r, ok := out.(app.ReceiptRecorder); ok {
			return r.Receipt(id)
		}
		return nil
	}
	if gate == nil {
		return keep()
	}
	return gate.confirm(keep)
}
