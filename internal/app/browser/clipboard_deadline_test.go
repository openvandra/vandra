package browser

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClipboardWaitersRespectCancellationAndGestureTime(t *testing.T) {
	p := &Page{}
	if err := p.lockClipboard(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer p.unlockClipboard()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := p.Paste(ctx, Clip{Text: "private"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("canceled paste waited for lock")
	}
	start = time.Now()
	_, copied, err := p.ClipboardKey(context.Background(), Key{Key: "c"})
	if err != nil || copied {
		t.Fatalf("expired queued gesture: copied=%v err=%v", copied, err)
	}
	if elapsed := time.Since(start); elapsed < clipboardGestureWindow || elapsed > clipboardGestureWindow+500*time.Millisecond {
		t.Fatalf("gesture waited %v", elapsed)
	}
}

func TestCDPBlockedPipeDoesNotHoldClipboardWaiters(t *testing.T) {
	inputR, inputW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inputR.Close() }()
	defer func() { _ = inputW.Close() }()
	outputR, outputW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outputR.Close() }()
	defer func() { _ = outputW.Close() }()
	c := pipeConn(outputR, inputW, nil)
	// Fill the real pipe without a reader. Transport cancellation must release it.
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.call(ctx, "", "Synthetic.large", map[string]string{"data": strings.Repeat("x", 1<<20)}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked pipe: %v", err)
	}
	if time.Since(start) > 400*time.Millisecond {
		t.Fatal("pipe write ignored deadline")
	}
	closed := make(chan struct{})
	defer close(closed)
	stalled := newConn(func() ([]byte, error) { <-closed; return nil, ErrClosed }, func(ctx context.Context, _ []byte) error { <-ctx.Done(); return ctx.Err() }, nil)
	p := &Page{b: &Browser{c: stalled}}
	if err := p.lockClipboard(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.unlockClipboard()
	// The same page must not keep its lock through a later canceled transaction.
	done := make(chan struct{})
	go func() { defer close(done); _, _, _ = p.ClipboardKey(context.Background(), Key{Key: "c"}) }()
	for len(p.clipboardGate) == 0 {
		time.Sleep(time.Millisecond)
	}
	// Hold a copy behind the stalled connection, then let a paste's own deadline expire.
	waiter, stop := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer stop()
	start = time.Now()
	if err := p.Paste(waiter, Clip{Text: "private"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("paste waiter: %v", err)
	}
	if time.Since(start) > 300*time.Millisecond {
		t.Fatal("hung transaction held a canceled waiter")
	}
	select {
	case <-done:
	case <-time.After(clipboardGestureWindow + 500*time.Millisecond):
		t.Fatal("copy exceeded its gesture deadline")
	}
}
