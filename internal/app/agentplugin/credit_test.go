package agentplugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type slowTurnWriter struct {
	io.Writer
	cancels int
}

func (w *slowTurnWriter) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte(cancelMethod)) {
		w.cancels++
	}
	if bytes.Contains(b, []byte(`"method":"turn"`)) && bytes.Contains(b, []byte("slow")) {
		time.Sleep(2 * time.Second)
	}
	return w.Writer.Write(b)
}

type prefetchAgent struct {
	testAgent
	started, release, finished chan struct{}
}

func (a *prefetchAgent) Project(line []byte) ([]*apppb.Item, error) {
	if string(line) == "ahead" {
		close(a.started)
		<-a.release
		close(a.finished)
	}
	return a.testAgent.Project(line)
}

func TestLostStreamCancelReclaimsCreditWaiter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lines")
	data := strings.Repeat("initial\n", maxWindow) + "ahead\n" + strings.Repeat("later\n", 32)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		requests, stdin := io.Pipe()
		replies, stdout := io.Pipe()
		closePipes := sync.OnceFunc(func() {
			_ = stdin.Close()
			_ = stdout.Close()
		})
		defer closePipes()
		w := &slowTurnWriter{Writer: stdin}
		node := newConn(replies, w, nil)
		node.abort = closePipes
		p := &Plugin{c: node}
		a := &prefetchAgent{testAgent{}, make(chan struct{}), make(chan struct{}), make(chan struct{})}
		release := sync.OnceFunc(func() { close(a.release) })
		defer release()
		s := &server{agent: a}
		s.c = newConn(requests, stdout, s.handle)
		go func() { _ = node.run() }()
		go func() { _ = s.c.run() }()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		streamDone := make(chan error, 1)
		go func() {
			r := app.LineRange{Path: path, To: int64(len(data)), Lines: 1}
			streamDone <- p.StreamLines(ctx, r, true, nil, func([]app.LineRead) error {
				<-ctx.Done()
				return ctx.Err()
			})
		}()
		synctest.Wait()
		id := node.next.Load()
		select {
		case <-a.started:
		default:
			t.Fatal("no projection ahead of the window")
		}
		node.mu.Lock()
		in := node.inbound[id]
		node.mu.Unlock()
		s.c.mu.Lock()
		out := s.c.outbound[id]
		s.c.mu.Unlock()
		if in == nil || out == nil || len(in.chunks) != maxWindow-1 || len(out.credit) != 0 {
			t.Fatal("initial window not exhausted")
		}

		turn := func(name string) error {
			return p.Turn(t.Context(), app.SessionRef{ID: name}, app.Prompt{Text: name}, &recorded{})
		}
		other := make(chan error, 1)
		go func() { other <- turn("slow") }()
		synctest.Wait()
		cancel()
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		node.mu.Lock()
		abandoned := len(node.inbound) == 0 && len(node.pending) == 1
		node.mu.Unlock()
		if len(streamDone) != 1 || !errors.Is(<-streamDone, context.Canceled) || !abandoned {
			t.Fatal("reader did not abandon its stream behind the busy writer")
		}
		if err := <-other; err != nil || w.cancels != 0 {
			t.Fatalf("other turn failed or cancellation was delivered: %v", err)
		}

		// The sender must time out on its own while both pipes stay open.
		time.Sleep(callTimeout)
		synctest.Wait()
		s.c.mu.Lock()
		if len(s.c.outbound) != 0 {
			t.Error("sender still waiting for credit after cancellation was lost")
		}
		if len(s.c.serving) != 1 {
			t.Error("stream handler left before joining the outstanding projection")
		}
		s.c.mu.Unlock()
		release()
		synctest.Wait()
		select {
		case <-a.finished:
		default:
			t.Fatal("prefetch did not exit")
		}
		node.mu.Lock()
		pending, inbound := len(node.pending), len(node.inbound)
		node.mu.Unlock()
		s.c.mu.Lock()
		outbound, serving := len(s.c.outbound), len(s.c.serving)
		s.c.mu.Unlock()
		if pending+inbound+outbound+serving != 0 {
			t.Errorf("registrations retained: pending=%d inbound=%d outbound=%d serving=%d",
				pending, inbound, outbound, serving)
		}
		if node.stopped() || s.c.stopped() || turn("next") != nil || p.c != node {
			t.Fatal("same connection did not serve another turn")
		}
	})
}
