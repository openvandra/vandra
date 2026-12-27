package acp

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// stuck leaves the agent end of an unbuffered pipe to the test.
func stuck(t *testing.T) (*Conn, *io.PipeReader) {
	t.Helper()
	toAgent, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	c := NewConn(toClient, fromClient, &recorder{})
	t.Cleanup(func() {
		c.Close(nil)
		_ = fromAgent.Close()
	})
	return c, toAgent
}

// A call to an agent that stops reading gives up by its deadline, and a
// prompt cancelled behind such a write ends, the connection with it.
func TestAWriteTheAgentDoesNotReadDoesNotHoldUpCancelling(t *testing.T) {
	c, _ := stuck(t)
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := c.NewSession(ctx, "/w"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > writeGrace+2*time.Second {
		t.Fatalf("ended with %v after %v", err, time.Since(start))
	}

	c, toAgent := stuck(t)
	turn, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Prompt(turn, PromptRequest{SessionID: "s1", Prompt: []ContentBlock{{Type: "text", Text: strings.Repeat("x", 1<<20)}}})
		done <- err
	}()
	// Cancellation before encoding finishes leaves the connection usable.
	// Take one byte so the write has started but cannot have finished.
	first := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(toAgent, b[:])
		first <- err
	}()
	select {
	case err := <-first:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("prompt ended before its first byte: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("prompt write did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prompt ended with %v", err)
		}
	case <-time.After(cancelGrace + 3*time.Second):
		t.Fatal("the prompt did not end")
	}
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("the connection outlived its stuck write")
	}
}
