package acp

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// stuck connects to an agent that never reads what it is sent.
func stuck(t *testing.T) *Conn {
	t.Helper()
	_, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	c := NewConn(toClient, fromClient, &recorder{})
	t.Cleanup(func() {
		c.Close(nil)
		_ = fromAgent.Close()
	})
	return c
}

// A call to an agent that stops reading gives up by its deadline, and a
// prompt cancelled behind such a write ends, the connection with it.
func TestAWriteTheAgentDoesNotReadDoesNotHoldUpCancelling(t *testing.T) {
	c := stuck(t)
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := c.NewSession(ctx, "/w"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("ended with %v after %v", err, time.Since(start))
	}

	c = stuck(t)
	turn, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.Prompt(turn, PromptRequest{SessionID: "s1", Prompt: []ContentBlock{{Type: "text", Text: strings.Repeat("x", 1<<20)}}})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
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
