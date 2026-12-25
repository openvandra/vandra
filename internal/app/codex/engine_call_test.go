package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestEngineRunnerRejectsUnOfferedAndUnboundedCalls(t *testing.T) {
	for _, tc := range []struct {
		name, tool, namespace, args string
		waiting                     int
	}{
		{name: "unknown", tool: "other", namespace: "null", args: `{}`},
		{name: "namespace", tool: "echo", namespace: `"other"`, args: `{}`},
		{name: "arguments", tool: "echo", namespace: "null", args: `"` + strings.Repeat("x", maxCallArguments) + `"`},
		{name: "capacity", tool: "echo", namespace: "null", args: `{}`, waiting: maxToolCalls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &pipe{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
			rpc := newRPC(p)
			t.Cleanup(rpc.close)
			r := &run{p: &engineProcess{rpc: rpc}, thread: "thread", turn: "turn", tools: map[string]string{"echo": "echo"}, pending: map[string]string{}, waiting: tc.waiting}
			var calls int
			a := &answering{r: r, send: func(e *apppb.BridgeEvent) error {
				if e.GetCall() != nil {
					calls++
				}
				return nil
			}}
			args := json.RawMessage(`{"threadId":"thread","turnId":"turn","callId":"call","tool":"` + tc.tool + `","namespace":` + tc.namespace + `,"arguments":` + tc.args + `}`)
			_, _, err := a.message(context.Background(), message{ID: json.RawMessage(`1`), Method: "item/tool/call", Params: args})
			if err != nil || calls != 0 {
				t.Fatalf("forwarded %d calls: %v", calls, err)
			}
			select {
			case reply := <-p.out:
				if !strings.Contains(string(reply), `"success":false`) {
					t.Fatalf("reply: %s", reply)
				}
			case <-t.Context().Done():
				t.Fatal("no refusal")
			}
		})
	}
}
