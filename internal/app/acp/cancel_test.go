package acp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// rawAgent is the agent's end of a connection, written line by line.
type rawAgent struct {
	in  *bufio.Reader
	out io.WriteCloser
}

func rawConnect(t *testing.T, h Handler) (*Conn, *rawAgent) {
	t.Helper()
	toAgent, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	c := NewConn(toClient, fromClient, h)
	t.Cleanup(func() {
		c.Close(nil)
		_ = fromAgent.Close()
		_ = toAgent.Close()
	})
	return c, &rawAgent{in: bufio.NewReader(toAgent), out: fromAgent}
}

func (a *rawAgent) send(t *testing.T, format string, args ...any) {
	t.Helper()
	if _, err := fmt.Fprintf(a.out, format+"\n", args...); err != nil {
		t.Fatal(err)
	}
}

func (a *rawAgent) read(t *testing.T) string {
	t.Helper()
	b, err := a.in.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// gated holds dispatch in its next Update until opened, and reports how
// each permission request it is asked ends.
type gated struct {
	entered, open chan struct{}
	once          sync.Once
	ended         chan error
}

func newGated(t *testing.T) *gated {
	g := &gated{entered: make(chan struct{}, 1), open: make(chan struct{}), ended: make(chan error, 1)}
	t.Cleanup(g.release)
	return g
}

func (g *gated) release() { g.once.Do(func() { close(g.open) }) }

func (g *gated) Update(SessionNotification) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.open
}

func (g *gated) RequestPermission(ctx context.Context, _ RequestPermissionRequest) (Outcome, error) {
	select {
	case <-ctx.Done():
		g.ended <- ctx.Err()
	case <-time.After(3 * time.Second):
		g.ended <- nil
	}
	return Outcome{OptionID: "allow"}, nil
}

const (
	anUpdate = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}`
	aRequest = `{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{"sessionId":"s1","toolCall":{"toolCallId":"c1"},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"}]}}`
)

// A permission request the agent cancels right after asking it is
// cancelled, however soon the cancel follows it, and answered cancelled.
func TestAPermissionRequestCancelledAtOnceIsCancelled(t *testing.T) {
	g := newGated(t)
	_, agent := rawConnect(t, g)
	agent.send(t, anUpdate)
	<-g.entered
	agent.send(t, aRequest)
	agent.send(t, `{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"p1"}}`)
	g.release()
	if err := <-g.ended; err == nil {
		t.Fatal("the request was not cancelled")
	}
	if got := agent.read(t); got != `{"id":"p1","jsonrpc":"2.0","result":{"outcome":{"outcome":"cancelled"}}}`+"\n" {
		t.Fatalf("answered %s", got)
	}
}

// A permission request of a turn read before the turn is cancelled, but
// not yet handled, is cancelled with it.
func TestCancellingATurnCancelsItsRequestsNotYetHandled(t *testing.T) {
	g := newGated(t)
	c, agent := rawConnect(t, g)
	turn, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.Prompt(turn, PromptRequest{SessionID: "s1"})
		done <- err
	}()
	agent.read(t) // the prompt
	agent.send(t, anUpdate)
	<-g.entered
	agent.send(t, aRequest)
	stop()
	agent.read(t) // the cancel
	g.release()
	if err := <-g.ended; err == nil {
		t.Fatal("the request was not cancelled")
	}
	agent.send(t, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"cancelled"}}`)
	if err := <-done; err == nil {
		t.Fatal("the cancelled prompt ended well")
	}
}

// pausedWriter pauses the first Write after writing through to w until
// released, reproducing a turn cancellation that lands after the peer
// read session/prompt but before Conn.write unregisters its AfterFunc.
type pausedWriter struct {
	w       io.WriteCloser
	wrote   chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *pausedWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.once.Do(func() {
		close(p.wrote)
		<-p.release
	})
	return n, err
}

func (p *pausedWriter) Close() error { return p.w.Close() }

// Cancelling a turn after the agent has read session/prompt, while the
// prompt write is still returning, must keep the connection open, send
// session/cancel, and cancel queued permission requests.
func TestCancellingATurnJustAfterPromptWriteKeepsConnAlive(t *testing.T) {
	g := newGated(t)
	toAgent, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	pw := &pausedWriter{
		w:       fromClient,
		wrote:   make(chan struct{}),
		release: make(chan struct{}),
	}
	c := NewConn(toClient, pw, g)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(pw.release) }) }
	t.Cleanup(func() {
		release()
		c.Close(nil)
		_ = fromAgent.Close()
		_ = toAgent.Close()
	})
	agent := &rawAgent{in: bufio.NewReader(toAgent), out: fromAgent}

	turn, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.Prompt(turn, PromptRequest{SessionID: "s1"})
		done <- err
	}()
	agent.read(t) // the prompt
	<-pw.wrote
	agent.send(t, anUpdate)
	<-g.entered
	agent.send(t, aRequest)
	stop()
	release()
	if got := agent.read(t); !strings.Contains(got, `"session/cancel"`) {
		t.Fatalf("expected session/cancel, got %s", got)
	}
	g.release()
	if err := <-g.ended; err == nil {
		t.Fatal("the request was not cancelled")
	}
	agent.send(t, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"cancelled"}}`)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled prompt ended with %v", err)
	}
}

// A prompt whose ctx has ended before it is sent is never sent: the agent
// never starts a turn only to be cancelled after.
func TestAPromptCancelledFirstIsNeverSent(t *testing.T) {
	c, agent := rawConnect(t, &recorder{})
	got := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(agent.in)
		got <- string(b)
	}()
	turn, stop := context.WithCancel(context.Background())
	stop()
	if _, err := c.Prompt(turn, PromptRequest{SessionID: "s1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt ended with %v", err)
	}
	c.Close(nil)
	if sent := <-got; strings.Contains(sent, "session/prompt") {
		t.Fatalf("the agent was sent %s", sent)
	}
}
