package acp

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"testing"
	"time"
)

// slowUpdates counts updates, handling each slowly, as a busy Handler may.
type slowUpdates struct {
	recorder
}

func (s *slowUpdates) Update(n SessionNotification) {
	time.Sleep(time.Millisecond)
	s.recorder.Update(n)
}

// An agent that writes its last updates and answer and then exits has
// them all handled: its end comes after them.
func TestWhatAnAgentWroteBeforeItEndedIsHandled(t *testing.T) {
	toAgent, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	const updates = 100
	go func() {
		// The agent reads the call, answers it after its updates, and ends.
		_, _ = bufio.NewReader(toAgent).ReadBytes('\n')
		for range updates {
			_, _ = fmt.Fprintln(fromAgent, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}`)
		}
		_, _ = fmt.Fprintln(fromAgent, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
		_ = fromAgent.Close()
	}()
	h := &slowUpdates{}
	c := NewConn(toClient, fromClient, h)
	t.Cleanup(func() { c.Close(nil) })
	res, err := c.Prompt(context.Background(), PromptRequest{SessionID: "s1"})
	if err != nil || res.StopReason != StopEndTurn {
		t.Fatalf("prompt %+v, %v", res, err)
	}
	if n := len(h.kinds()); n != updates {
		t.Fatalf("%d updates handled", n)
	}
	<-c.Done()
}
