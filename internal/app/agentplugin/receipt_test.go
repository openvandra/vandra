package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const goodReceipt = "0123456789abcdef:synthetic"

// receiptAgent acknowledges its turns with execution receipts, well
// formed or not as the prompt says, and answers a turn followed again as
// the session's native id says.
type receiptAgent struct{ testAgent }

func (receiptAgent) ExecutionReceipts() {}

func (a receiptAgent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	r := out.(app.ReceiptRecorder)
	given := map[string]string{
		"receipt":       goodReceipt,
		"receipt-short": "0123456789",
		"receipt-huge":  strings.Repeat("a", 129),
		"receipt-chars": "0123456789abcdef/../x",
	}
	if id, ok := given[p.Text]; ok {
		if err := r.Receipt(id); err != nil {
			return err
		}
		return out.Live(app.Live{Item: &apppb.Item{Id: "after"}})
	}
	return a.testAgent.Turn(ctx, s, p, out)
}

func (receiptAgent) Reattach(_ context.Context, s app.SessionRef, out app.Output) error {
	r := out.(app.ReceiptRecorder)
	switch s.Native {
	case "liar":
		// Tells of the turn before answering for its execution.
		_ = out.Live(app.Live{Item: &apppb.Item{Id: "unconfirmed"}})
		return nil
	case "other":
		// Another execution, as a process at rest for a later one.
		return r.Receipt("ffffffffffffffff:another")
	case "silent":
		return nil
	case "wrong-then-right":
		_ = r.Receipt("ffffffffffffffff:another")
		if err := r.Receipt(s.Receipt); err != nil {
			return err
		}
		return out.Live(app.Live{Item: &apppb.Item{Id: "unconfirmed"}})
	case "twice":
		if err := r.Receipt(s.Receipt); err != nil {
			return err
		}
		_ = r.Receipt(s.Receipt)
		return out.Live(app.Live{Item: &apppb.Item{Id: "unconfirmed"}})
	case "lost":
		// Loses track of its process before answering for it.
		return app.ErrLostTrack
	}
	if s.Receipt != "" {
		if err := r.Receipt(s.Receipt); err != nil {
			return err
		}
	}
	return out.Live(app.Live{Item: &apppb.Item{Id: "again"}})
}

// receiptRecorded is what the Node keeps of a turn, its receipts with it.
type receiptRecorded struct {
	*recorded
	rmu      sync.Mutex
	receipts []string
}

func (o *receiptRecorded) Receipt(id string) error {
	o.rmu.Lock()
	defer o.rmu.Unlock()
	o.receipts = append(o.receipts, id)
	return nil
}

func newReceiptRecorded() *receiptRecorded { return &receiptRecorded{recorded: &recorded{}} }

func TestOnlyWellFormedDeclaredReceiptsCrossThePlugin(t *testing.T) {
	p := startAs(t, "receipting")
	if !p.Declares(reflect.TypeFor[app.Receipting]()) {
		t.Fatal("receipts not declared")
	}
	out := newReceiptRecorded()
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: "receipt"}, out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.receipts, []string{goodReceipt}) || !slices.Equal(out.live, []string{"after"}) {
		t.Fatalf("the Node kept %v, shown %v", out.receipts, out.live)
	}
	for _, prompt := range []string{"receipt-short", "receipt-huge", "receipt-chars"} {
		out := newReceiptRecorded()
		if err := p.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: prompt}, out); err == nil || len(out.receipts) != 0 || len(out.live) != 0 {
			t.Fatalf("%s: kept %v, shown %v, ended %v", prompt, out.receipts, out.live, err)
		}
	}

	plain := start(t)
	if plain.Declares(reflect.TypeFor[app.Receipting]()) {
		t.Fatal("a plugin without receipts was taken to give them")
	}
	out = newReceiptRecorded()
	if err := plain.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: "undeclared-receipt"}, out); err == nil || len(out.receipts) != 0 {
		t.Fatalf("an undeclared receipt was kept: %v, %v", out.receipts, err)
	}
}

func TestATurnIsFollowedAgainOnlyOnItsReceipt(t *testing.T) {
	p := startAs(t, "receipting")
	out := newReceiptRecorded()
	if err := p.Reattach(t.Context(), app.SessionRef{ID: "s", Native: "n", Receipt: goodReceipt}, out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.receipts, []string{goodReceipt}) || !slices.Equal(out.live, []string{"again"}) {
		t.Fatalf("followed again with %v, shown %v", out.receipts, out.live)
	}
	for _, native := range []string{"liar", "other", "silent", "wrong-then-right", "lost"} {
		out := newReceiptRecorded()
		err := p.Reattach(t.Context(), app.SessionRef{ID: "s", Native: native, Receipt: goodReceipt}, out)
		if !errors.Is(err, app.ErrReceiptMismatch) || !errors.Is(err, app.ErrNoTurn) || len(out.receipts) != 0 || len(out.live) != 0 {
			t.Fatalf("%s: ended %v, kept %v, shown %v", native, err, out.receipts, out.live)
		}
	}
	// A turn without one, as a compaction, is followed as before.
	out = newReceiptRecorded()
	if err := p.Reattach(t.Context(), app.SessionRef{ID: "s", Native: "n"}, out); err != nil || !slices.Equal(out.live, []string{"again"}) {
		t.Fatalf("followed %v: %v", out.live, err)
	}
}

func TestASecondReceiptRefusesWhatFollows(t *testing.T) {
	p := startAs(t, "receipting")
	out := newReceiptRecorded()
	err := p.Reattach(t.Context(), app.SessionRef{ID: "s", Native: "twice", Receipt: goodReceipt}, out)
	if !errors.Is(err, app.ErrReceiptMismatch) || len(out.live) != 0 {
		t.Fatalf("ended %v, shown %v", err, out.live)
	}
}

// serveReceiptsOnly is a plugin that claims receipts without reattach,
// and gives one with each turn.
func serveReceiptsOnly() int {
	var c *conn
	c = newConn(os.Stdin, os.Stdout, func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		switch method {
		case "initialize":
			return &apppb.PluginInfo{Protocol: Protocol, Capabilities: []string{capReceipts}}, nil
		case "turn":
			var in apppb.PluginTurn
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginEmpty{}, c.call(ctx, "output/receipt", &apppb.PluginReceipt{Out: in.GetOut(), Receipt: goodReceipt}, nil)
		}
		return nil, errNotFound
	})
	if err := c.run(); !errors.Is(err, ErrStopped) {
		return 1
	}
	return 0
}

// serveOutputFirst is a plugin that follows a turn again sending output
// and the turn's receipt right behind it, in one write.
func serveOutputFirst() int {
	var c *conn
	c = newConn(os.Stdin, os.Stdout, func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		switch method {
		case "initialize":
			return &apppb.PluginInfo{Protocol: Protocol, Capabilities: []string{capReattach, capReceipts}}, nil
		case "reattach":
			var in apppb.PluginReattach
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			var frames []byte
			var answers []chan *message
			for _, call := range []struct {
				method string
				in     proto.Message
			}{
				{"output/live", &apppb.PluginLive{Out: in.GetOut(), Item: &apppb.Item{Id: "early"}}},
				{"output/receipt", &apppb.PluginReceipt{Out: in.GetOut(), Receipt: in.GetSession().GetReceipt()}},
			} {
				b, err := protojson.Marshal(call.in)
				if err != nil {
					return nil, err
				}
				id, answer := c.next.Add(1), make(chan *message, 1)
				c.mu.Lock()
				c.pending[id] = answer
				c.mu.Unlock()
				frame, err := (&message{JSONRPC: "2.0", ID: &id, Method: call.method, Params: b}).encode()
				if err != nil {
					return nil, err
				}
				frames, answers = append(frames, frame...), append(answers, answer)
			}
			c.writing <- struct{}{}
			_, err := c.w.Write(frames)
			<-c.writing
			if err != nil {
				return nil, err
			}
			for _, answer := range answers {
				<-answer
			}
			return &apppb.PluginEmpty{}, nil
		}
		return nil, errNotFound
	})
	if err := c.run(); !errors.Is(err, ErrStopped) {
		return 1
	}
	return 0
}

// Whichever of the two is handled first, the output came first.
func TestOutputSentJustBeforeTheReceiptIsRefused(t *testing.T) {
	p := startAs(t, "output-first")
	for range 100 {
		out := newReceiptRecorded()
		err := p.Reattach(t.Context(), app.SessionRef{ID: "s", Native: "n", Receipt: goodReceipt}, out)
		if !errors.Is(err, app.ErrReceiptMismatch) || len(out.receipts) != 0 || len(out.live) != 0 {
			t.Fatalf("ended %v, kept %v, shown %v", err, out.receipts, out.live)
		}
	}
}

// What a plugin sends under an id not yet given is never taken for the
// call later given it, however late it is handled.
func TestOutputForACallNotYetOpenIsRefused(t *testing.T) {
	for method, in := range map[string]proto.Message{
		"output/live":    &apppb.PluginLive{Out: "1", Item: &apppb.Item{Id: "early"}},
		"output/receipt": &apppb.PluginReceipt{Out: "1", Receipt: goodReceipt},
	} {
		p := &Plugin{info: &apppb.PluginInfo{Capabilities: []string{capReattach, capReceipts}}}
		params, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := p.arrive(method, params, true)
		out, gate := newReceiptRecorded(), &receiptGate{want: goodReceipt}
		id, done := p.withGatedOut(out, gate)
		defer done()
		if id != "1" {
			t.Fatalf("opened as %q", id)
		}
		if err := take(gate, goodReceipt, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err == nil {
			_, err = handle(t.Context(), method, params)
		}
		if err == nil || len(out.live) != 0 || len(out.receipts) != 0 {
			t.Fatalf("%s: answered %v, kept %v, shown %v", method, err, out.receipts, out.live)
		}
	}
}

// A receipt sent as a notification has no answer to wait for: it is never
// kept, nor is the turn's receipt sent properly after it.
func TestAReceiptWithoutAnIDIsRefused(t *testing.T) {
	p := &Plugin{info: &apppb.PluginInfo{Capabilities: []string{capReattach, capReceipts}}}
	out, gate := newReceiptRecorded(), &receiptGate{want: goodReceipt}
	id, done := p.withGatedOut(out, gate)
	defer done()
	params, err := protojson.Marshal(&apppb.PluginReceipt{Out: id, Receipt: goodReceipt})
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(strings.NewReader(`{"jsonrpc":"2.0","method":"output/receipt","params":`+string(params)+"}\n"), io.Discard, p.handle)
	c.arrive = p.arrive
	// It returns once what it read is handled.
	_ = c.run()
	if len(out.receipts) != 0 || !gate.refused {
		t.Fatalf("kept %v, refused %v", out.receipts, gate.refused)
	}
	if _, err := p.arrive("output/receipt", params, true); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("the receipt sent after it: %v", err)
	}
}

func TestReceiptsWithoutReattachAreNotKept(t *testing.T) {
	p := startAs(t, "receipts-only")
	if p.Declares(reflect.TypeFor[app.Receipting]()) {
		t.Fatal("receipts without reattach declared")
	}
	out := newReceiptRecorded()
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: "x"}, out); err == nil || len(out.receipts) != 0 {
		t.Fatalf("kept %v, ended %v", out.receipts, err)
	}
}

// take has g keep the receipt id as one arriving and then handled.
func take(g *receiptGate, id string, keep func() error) error {
	if err := g.claim(id); err != nil {
		return err
	}
	return g.confirm(keep)
}

func TestAGateRefusedStaysRefused(t *testing.T) {
	keep := func() error { return nil }
	failing := errors.New("not kept")
	for name, steps := range map[string]func(g *receiptGate){
		"wrong then right": func(g *receiptGate) {
			_ = take(g, "ffffffffffffffff:another", keep)
			if err := take(g, goodReceipt, keep); err == nil {
				t.Error("the right receipt after a wrong one was kept")
			}
		},
		"twice": func(g *receiptGate) {
			if err := take(g, goodReceipt, keep); err != nil {
				t.Error(err)
			}
			if err := take(g, goodReceipt, keep); err == nil {
				t.Error("a second receipt was taken")
			}
		},
		"not kept": func(g *receiptGate) {
			if err := take(g, goodReceipt, func() error { return failing }); !errors.Is(err, failing) || !errors.Is(err, app.ErrReceiptMismatch) {
				t.Errorf("taking: %v", err)
			}
		},
		"never arrived": func(g *receiptGate) {
			if err := g.confirm(func() error { t.Error("kept"); return nil }); err == nil {
				t.Error("a receipt that never arrived was confirmed")
			}
		},
		"output first": func(g *receiptGate) {
			_ = g.admit()
			if err := take(g, goodReceipt, keep); err == nil {
				t.Error("a receipt after output was kept")
			}
		},
	} {
		g := &receiptGate{want: goodReceipt}
		steps(g)
		if err := g.admit(); !errors.Is(err, app.ErrReceiptMismatch) {
			t.Errorf("%s: output admitted", name)
		}
		if err := g.end(context.Background(), nil); !errors.Is(err, app.ErrReceiptMismatch) {
			t.Errorf("%s: ended %v", name, err)
		}
	}
}

func TestOnlyTheNodeEndingAnUnconfirmedReattachStands(t *testing.T) {
	g := &receiptGate{want: goodReceipt}
	if err := g.end(context.Background(), app.ErrLostTrack); !errors.Is(err, app.ErrReceiptMismatch) || errors.Is(err, app.ErrLostTrack) {
		t.Fatalf("losing track before the receipt: %v", err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(app.ErrDetached)
	g = &receiptGate{want: goodReceipt}
	if err := g.end(ctx, app.ErrDetached); !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detaching: %v", err)
	}
}

// Output a plugin sends as following the turn ends is held back by the
// gate it came with, however late it is handled.
func TestOutputRacingTheEndOfAReattachIsRefused(t *testing.T) {
	g := &receiptGate{want: goodReceipt}
	if err := take(g, goodReceipt, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() { _ = g.admit() })
	}
	if err := g.end(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := g.admit(); err == nil {
		t.Fatal("output admitted after the call ended")
	}
}
