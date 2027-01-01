package agentplugin

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type compactingAgent struct{ readingAgent }

func (a compactingAgent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.CompactWithInstructions(ctx, s, out, "")
}

// The agent accepts the command but learns the native id only after
// the Node tells it to detach.
func (compactingAgent) CompactWithInstructions(ctx context.Context, _ app.SessionRef, out app.Output, instructions string) error {
	if err := out.Live(app.Live{Item: &apppb.Item{Id: instructions}}); err != nil {
		return err
	}
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), app.ErrDetached) {
		return ctx.Err()
	}
	if err := out.(app.NativeTurnBinder).BindTurn("native-summary"); err != nil {
		return err
	}
	return context.Cause(ctx)
}

type turnRecorder struct {
	recorded
	started chan string
	turn    chan string
}

func (o *turnRecorder) Live(l app.Live) error {
	o.started <- l.Item.GetId()
	return nil
}

func (o *turnRecorder) BindTurn(id string) error {
	o.turn <- id
	return nil
}

func TestDetachBeforeCompactionBindsItsNativeTurn(t *testing.T) {
	p := startAs(t, "compacting")
	if !p.Declares(reflect.TypeFor[app.InstructedCompactor]()) {
		t.Fatal("missing compaction guidance capability")
	}
	out := &turnRecorder{started: make(chan string, 1), turn: make(chan string, 1)}
	s := app.SessionRef{ID: "s", Native: "thread"}
	ctx, detach := context.WithCancelCause(t.Context())
	defer detach(nil)
	done := make(chan error, 1)
	go func() { done <- p.CompactWithInstructions(ctx, s, out, "keep decisions") }()
	select {
	case guidance := <-out.started:
		if guidance != "keep decisions" {
			t.Fatalf("guidance: %q", guidance)
		}
	case err := <-done:
		t.Fatalf("ended before detach: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("compaction did not start")
	}
	detach(app.ErrDetached)
	if err := <-done; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	select {
	case s.NativeTurn = <-out.turn:
	default:
		t.Fatal("detached before binding the native turn")
	}
	p.Detach()
	next := startAs(t, "compacting")
	replay := &recorded{}
	if err := next.Reattach(t.Context(), s, replay); err != nil {
		t.Fatal(err)
	}
	if len(replay.live) != 1 || replay.live[0] != "again-threadnative-summary" {
		t.Fatalf("reattach reported %v", replay.live)
	}
}

type compactMeter struct{ lineMeter }

func (compactMeter) Line([]byte) []app.Usage {
	return []app.Usage{{Compacted: true, At: time.UnixMilli(1234), Boundary: &apppb.CompactBoundary{Trigger: "auto"}}}
}
func (compactingAgent) Meter() app.Meter { return compactMeter{} }

func TestPluginMeterPreservesCompactionBoundary(t *testing.T) {
	got := startAs(t, "compacting").Meter().Line([]byte("boundary"))
	if len(got) != 1 || !got[0].Compacted || got[0].At.UnixMilli() != 1234 || got[0].Boundary.GetTrigger() != "auto" {
		t.Fatalf("usage: %v", got)
	}
}

func TestStalledPluginCannotHoldUpDetach(t *testing.T) {
	for _, stage := range []string{"compact write", "compact reply", "cancel before restart", "detach reply"} {
		t.Run(stage, func(t *testing.T) {
			p := startAs(t, "stuck")
			c := p.c
			const wait = 150 * time.Millisecond
			defer c.abort()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if stage == "detach reply" {
					p.stop(true, wait)
					return
				}
				run, detach := context.WithCancelCause(t.Context())
				ctx, cancel := context.WithCancel(run)
				defer cancel()
				if stage == "cancel before restart" {
					cancel()
				}
				detach(app.ErrDetached)
				defer p.BeginShutdownWithin(wait)()
				var guidance string
				if stage == "compact write" {
					guidance = strings.Repeat("x", 2<<20)
				}
				_ = p.CompactWithInstructions(ctx, app.SessionRef{ID: "s"}, &recorded{}, guidance)
			}()
			timeout := time.After(4 * time.Second)
			for _, ch := range []<-chan struct{}{done, c.done} {
				select {
				case <-ch:
				case <-timeout:
					t.Fatal("detach stalled")
				}
			}
		})
	}
}

func TestCompactLineSessionRef(t *testing.T) {
	for _, target := range []int64{0, 140000, 300000} {
		r := app.SessionRef{IdleCompact: true, IdleCompactThreshold: target}
		got := sessionIn(sessionOut(r))
		if !got.IdleCompact || got.IdleCompactThreshold != target {
			t.Fatalf("lost launch target %d", target)
		}
	}
	if got := sessionIn(&apppb.PluginSessionRef{}); got.IdleCompact || got.IdleCompactThreshold != 0 {
		t.Fatal("managed a legacy launch")
	}
}

func (compactingAgent) SupportsIdleCompact()       {}
func (compactingAgent) CompactionMeter() app.Meter { return lineMeter{} }

func TestCompactionMeterAcrossPlugin(t *testing.T) {
	p := startAs(t, "compacting")
	if !p.Declares(reflect.TypeFor[app.IdleCompactor]()) {
		t.Fatal("missing stateful compactor")
	}
	got := app.CompactionMeter(p).Line([]byte("measurement"))
	if len(got) != 1 || got[0].ID != "measurement" {
		t.Fatalf("wrong meter: %v", got)
	}
}
