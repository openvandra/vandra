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

	"github.com/Bowl42/vandra/internal/app"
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

type trickleWriter struct{ stopped chan struct{} }

func (w trickleWriter) Write(b []byte) (int, error) {
	select {
	case <-w.stopped:
		return 0, io.ErrClosedPipe
	case <-time.After(2 * time.Second):
		return len(b), nil
	}
}

func TestSteerBoundsWholeDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := trickleWriter{make(chan struct{})}
		c := newConn(nil, w, nil)
		c.abort = sync.OnceFunc(func() { close(w.stopped) })
		p := &Plugin{c: c}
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
		select {
		case <-w.stopped:
		case <-time.After(31 * time.Second):
			t.Fatal("progress renewed the whole-frame deadline")
		}
		synctest.Wait()
		if len(c.writing) != 0 || len(c.pending) != 0 {
			t.Fatal("aborted drain retained writer or pending call")
		}
	})
}
