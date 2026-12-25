package plugincheck

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// output stands in for the Node a turn reports to. It keeps what the
// checks look at, and refuses whatever the agent asks for.
type output struct {
	mu     sync.Mutex
	native string
	// live are the ids of the items still shown as being written, and
	// updates how often one was.
	live     map[string]bool
	updates  int
	asked    int
	nameless bool
	// begun is closed at the first live item.
	begun     chan struct{}
	beginOnce sync.Once
}

func newOutput(native string) *output {
	return &output{native: native, live: map[string]bool{}, begun: make(chan struct{})}
}

func (o *output) Bind(native string) error {
	if native == "" {
		return errors.New("bound to no id")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.native = native
	return nil
}

func (o *output) Live(l app.Live) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.live, l.Replaces)
	if l.Item != nil {
		o.live[l.Item.GetId()] = true
		o.nameless = o.nameless || l.Item.GetId() == ""
		o.updates++
		o.beginOnce.Do(func() { close(o.begun) })
	}
	return nil
}

func (o *output) Ask(_ context.Context, r *apppb.Request) (app.Answer, error) {
	o.mu.Lock()
	o.asked++
	o.mu.Unlock()
	// One that stops the turn as well is taken only for want of another.
	for _, kind := range []apppb.OptionKind{apppb.OptionKind_OPTION_KIND_REJECT, apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP} {
		for _, op := range r.GetPermission().GetOptions() {
			if op.GetKind() == kind {
				return app.Answer{Option: op.GetId()}, nil
			}
		}
	}
	return app.Answer{}, nil
}

func (o *output) Call(context.Context, string, json.RawMessage) (string, error) {
	return "", errors.New("no tools are offered")
}

func (o *output) Submitted()                        {}
func (o *output) Alive()                            {}
func (o *output) Applied() error                    { return nil }
func (o *output) Moved(string) error                { return nil }
func (o *output) Commands([]*apppb.Command) error   { return nil }
func (o *output) Limits([]*apppb.LimitWindow) error { return nil }
func (o *output) BindTurn(string) error             { return nil }

func (o *output) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error { return nil }

func (o *output) Receipt(id string) error {
	if !app.ValidReceipt(id) {
		return errors.New("invalid execution receipt")
	}
	return nil
}
