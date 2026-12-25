package agentplugin

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

type handoffPluginAgent struct{ testAgent }

func (handoffPluginAgent) Turn(_ context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	hb := out.(app.HandoffBinder)
	switch p.Text {
	case "handoff-ok":
		return hb.BindHandoff("fresh-" + s.ID)
	case "handoff-rollback":
		if err := hb.BindHandoff("fresh-" + s.ID); err != nil {
			return err
		}
		if err := hb.RollbackHandoff(s.Native); err != nil {
			return err
		}
		return errors.New("rejected")
	}
	return out.Bind("regular-" + s.ID)
}

type handoffRecorder struct {
	recorded
	handoffs  []string
	rollbacks []string
}

func (o *handoffRecorder) BindHandoff(native string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.native = native
	o.handoffs = append(o.handoffs, native)
	return nil
}

func (o *handoffRecorder) RollbackHandoff(previous string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.native = previous
	o.rollbacks = append(o.rollbacks, previous)
	return nil
}

func TestPluginHandoffBindAndRollback(t *testing.T) {
	p := startAs(t, "handoff")

	r1 := &handoffRecorder{}
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s1", Native: "old-1"}, app.Prompt{Text: "handoff-ok"}, r1); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r1.handoffs, []string{"fresh-s1"}) || len(r1.rollbacks) != 0 {
		t.Fatalf("handoff-ok: handoffs=%v rollbacks=%v", r1.handoffs, r1.rollbacks)
	}

	r2 := &handoffRecorder{}
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s2", Native: "old-2"}, app.Prompt{Text: "handoff-rollback"}, r2); err == nil {
		t.Fatal("expected rejection error after rollback")
	}
	if !slices.Equal(r2.handoffs, []string{"fresh-s2"}) || !slices.Equal(r2.rollbacks, []string{"old-2"}) || r2.native != "old-2" {
		t.Fatalf("handoff-rollback: native=%q handoffs=%v rollbacks=%v", r2.native, r2.handoffs, r2.rollbacks)
	}

	// Reject malformed bind carrying both preserve_history and rollback.
	out := &handoffRecorder{}
	raw, err := protojson.Marshal(&apppb.PluginBind{Native: "x", PreserveHistory: true, Rollback: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.output(t.Context(), &opened{out: out}, "output/bind", raw); err == nil || out.native != "" {
		t.Fatalf("mutually exclusive bind flags bound %q, %v", out.native, err)
	}
}

// A turn followed again moves the session to another thread, or back, only
// once it has shown the turn's receipt.
func TestAHandoffWaitsForTheReceipt(t *testing.T) {
	p := startAs(t, "handoff")
	for _, in := range []*apppb.PluginBind{{Native: "x", PreserveHistory: true}, {Native: "x", Rollback: true}} {
		out := &handoffRecorder{}
		id, done := p.withGatedOut(out, &receiptGate{want: goodReceipt})
		in.Out = id
		raw, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.arrive("output/bind", raw, true); !errors.Is(err, app.ErrReceiptMismatch) || out.native != "" {
			t.Fatalf("bound %q, %v", out.native, err)
		}
		done()
	}
}
