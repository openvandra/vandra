package agentplugin

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/turnctx"
)

// Even at full reads the steering frame takes longer than ten seconds.
type dripReader struct{ read int }

func (r *dripReader) Read(b []byte) (int, error) {
	const chunk = 32 << 10
	if r.read == chunk {
		time.Sleep(170 * time.Millisecond)
		r.read = 0
	}
	n, err := os.Stdin.Read(b[:min(len(b), chunk-r.read)])
	r.read += n
	return n, err
}

func TestSteerDrainsWithoutHoldingCaller(t *testing.T) {
	p := startAs(t, "drip-reader")
	c := p.c
	defer c.abort()
	if err := os.WriteFile(filepath.Join(p.init.Dir, "resume"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writing := make(chan struct{}, 1)
	c.w = observedWriter{c.w, writing}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	steered := make(chan error, 1)
	go func() {
		steered <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: strings.Repeat("x", 2<<20)})
	}()
	awaitSteer(t, writing)
	awaitSteer(t, writing)
	cancel()
	other := make(chan error, 1)
	go func() {
		other <- p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: "next"}, &recorded{})
	}()
	select {
	case err := <-steered:
		if err != app.ErrSteerUnconfirmed {
			t.Fatalf("partial steering returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("caller waited for the slow frame to drain")
	}
	select {
	case err := <-other:
		if err != nil || c.stopped() {
			t.Fatalf("slow frame interrupted the next turn: %v", err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("shared writer did not drain")
	}
}

// Stop exactly the cancellation frame while it owns the writer.
type heldCancel struct {
	io.Writer
	blocked chan struct{}
	release chan struct{}
}

func (w heldCancel) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte(cancelMethod)) {
		close(w.blocked)
		<-w.release
	}
	return w.Writer.Write(b)
}

func TestSteerCancellationOwnsBlockedWriter(t *testing.T) {
	p := startAs(t, "slow-reader")
	c := p.c
	defer c.abort()
	writing := make(chan struct{}, 1)
	w := heldCancel{observedWriter{c.w, writing}, make(chan struct{}), make(chan struct{})}
	c.w = w
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	steered := make(chan error, 1)
	go func() {
		steered <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: "once"})
	}()
	awaitSteer(t, writing)
	// The request is completely written before cancellation begins.
	c.writing <- struct{}{}
	<-c.writing
	cancel()
	awaitSteer(t, w.blocked)
	select {
	case err := <-steered:
		if err != app.ErrSteerUnconfirmed || c.stopped() {
			t.Errorf("blocked cancellation returned %v or stopped shared plugin", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("caller stuck writing cancellation")
	}
	close(w.release)
	if err := os.WriteFile(filepath.Join(p.init.Dir, "resume"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: "next"}, &recorded{}); err != nil {
		t.Fatal(err)
	}
}

type trickleWriter struct {
	stopped chan struct{}
	cancels int
}

func (w *trickleWriter) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte(cancelMethod)) {
		w.cancels++
	}
	if len(b) < 1024 {
		return len(b), nil
	}
	select {
	case <-w.stopped:
		return 0, io.ErrClosedPipe
	case <-time.After(2 * time.Second):
		return len(b), nil
	}
}

func TestUnconfirmedSteerInterruptsCancelledTurnWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &trickleWriter{stopped: make(chan struct{})}
		c := newConn(nil, w, nil)
		c.abort = sync.OnceFunc(func() { close(w.stopped) })
		defer c.abort()
		p := &Plugin{c: c}
		user, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx, fail := turnctx.WithSteeringFailure(user)
		defer fail()
		out := &recorded{}
		done := make(chan error, 1)
		go func() {
			done <- p.Turn(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: strings.Repeat("x", 128<<10)}, out)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("ordinary cancellation abandoned the turn")
		}
		fail()
		synctest.Wait()
		if len(done) != 1 || <-done != app.ErrSteerUnconfirmed || !out.submitted || len(c.pending) != 0 {
			t.Fatal("later steering failure did not release the turn")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if w.cancels != 1 || len(c.writing) != 0 {
			t.Fatal("the frame did not drain with one cancellation")
		}
	})
}

func TestSteerBoundsWholeDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &trickleWriter{stopped: make(chan struct{})}
		reader, child := io.Pipe()
		c := newConn(reader, w, nil)
		c.abort = sync.OnceFunc(func() {
			close(w.stopped)
			_ = child.Close()
		})
		defer c.abort()
		go func() { _ = c.run() }()
		p := &Plugin{c: c}
		out := &recorded{}
		turn := make(chan error, 1)
		go func() {
			turn <- p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: "other"}, out)
		}()
		synctest.Wait()
		short, abandon := context.WithCancel(t.Context())
		defer abandon()
		queued := make(chan error, 1)
		go func() {
			queued <- p.Steer(short, app.SessionRef{ID: "other"}, app.Prompt{Text: "short"})
		}()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: strings.Repeat("x", 2<<20)})
		}()
		synctest.Wait()
		cancel()
		if err := awaitSteer(t, done); err != app.ErrSteerUnconfirmed {
			t.Fatalf("cancelled steering returned %v", err)
		}
		abandon()
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		if len(queued) != 1 || <-queued != app.ErrSteerUnconfirmed || w.cancels != 0 || len(c.pending) != 1 {
			t.Fatal("queued cancellation did not give up independently")
		}
		time.Sleep(28 * time.Second)
		synctest.Wait()
		if c.stopped() || len(turn) != 0 {
			t.Fatal("aborted the shared turn before the drain deadline")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !c.stopped() || len(turn) != 1 || <-turn == nil || !out.submitted || w.cancels != 0 {
			t.Fatal("drain did not end the outstanding turn as submitted")
		}
		if len(c.writing) != 0 || len(c.pending) != 0 {
			t.Fatal("aborted drain retained writer or pending call")
		}
	})
}
