package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInputDoesNotWaitForOrQueueCaptureWakeups(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
	wakes := make(chan int64, 1)
	var count, applied atomic.Int32
	conn := newConn(func() ([]byte, error) {
		data, ok := <-replies
		if !ok {
			return nil, ErrClosed
		}
		return data, nil
	}, func(_ context.Context, data []byte) error {
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return err
		}
		if request.Method == "Runtime.evaluate" {
			count.Add(1)
			select {
			case wakes <- request.ID:
			default:
			}
		} else {
			if strings.HasPrefix(request.Method, "Input.") {
				applied.Add(1)
			}
			reply, _ := json.Marshal(message{ID: request.ID, Result: json.RawMessage(`{}`)})
			replies <- reply
		}
		return nil
	}, nil)
	b := &Browser{c: conn}
	b.capture.page = "capture"
	b.capture.streams = map[string]captureStream{"source": {id: 1}}
	p := &Page{b: b, Target: "source", session: "source", life: ctx}
	input, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	for i := range 100 {
		if i%10 == 0 {
			b.capture.mu.Lock()
			b.capture.streams[p.Target] = captureStream{id: int64(i + 2)}
			b.capture.mu.Unlock()
		}
		if err := p.Mouse(input, Mouse{Type: "mouseWheel", X: 10, Y: 10, DeltaY: 10}); err != nil {
			t.Fatal(err)
		}
	}
	if got := applied.Load(); got != 100 {
		t.Fatalf("applied %d inputs while capture was blocked", got)
	}
	var first int64
	select {
	case first = <-wakes:
	case <-input.Done():
		t.Fatal("no activity wakeup")
	}
	if got := count.Load(); got != 1 {
		t.Fatalf("queued %d activity wakeups", got)
	}
	// Releasing the extension makes another wakeup possible after the rate limit.
	reply, _ := json.Marshal(message{ID: first, Result: json.RawMessage(`{}`)})
	replies <- reply
	idle := func() {
		t.Helper()
		deadline := time.After(time.Second)
		for {
			p.mu.Lock()
			waking := p.inputWaking
			p.mu.Unlock()
			if !waking {
				return
			}
			select {
			case <-time.After(time.Millisecond):
			case <-deadline:
				t.Fatal("capture wakeup did not finish")
			}
		}
	}
	idle()
	time.Sleep(changeEvery + 10*time.Millisecond)
	if err := p.Mouse(input, Mouse{Type: "mouseWheel", X: 10, Y: 10, DeltaY: 10}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wakes:
	case <-input.Done():
		t.Fatal("activity did not resume")
	}
	cancel()
	idle()
}
