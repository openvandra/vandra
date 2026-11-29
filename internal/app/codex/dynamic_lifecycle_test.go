package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func callingTurn(t *testing.T, out *recorder) (*turn, *pipe) {
	t.Helper()
	p := &pipe{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
	r := newRPC(p)
	t.Cleanup(r.close)
	turn := &turn{ctx: ctx(t), r: r, out: out, thread: "parent", id: "turn", text: map[string]*partial{}, changes: map[string]json.RawMessage{}}
	t.Cleanup(turn.stopAsks)
	return turn, p
}

func toolRequest(id int) message {
	return message{ID: json.RawMessage(fmt.Sprint(id)), Method: "item/tool/call",
		Params: json.RawMessage(fmt.Sprintf(`{"callId":"call-%d","namespace":"vandra","tool":"echo","arguments":{}}`, id))}
}

func TestDynamicToolCallsAreBounded(t *testing.T) {
	entered := make(chan struct{}, maxToolCalls+1)
	r := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	turn, p := callingTurn(t, r)
	for i := range maxToolCalls {
		turn.request(toolRequest(i))
	}
	for range maxToolCalls {
		select {
		case <-entered:
		case <-turn.ctx.Done():
			t.Fatal("call never entered")
		}
	}
	turn.request(toolRequest(maxToolCalls))
	select {
	case b := <-p.out:
		if !strings.Contains(string(b), `"success":false`) || !strings.Contains(string(b), "Error: too many tool calls under way") {
			t.Fatalf("reply %s", b)
		}
	case <-turn.ctx.Done():
		t.Fatal("no refusal")
	}
	turn.cancelCall("call-0")
	turn.request(toolRequest(maxToolCalls + 1))
	select {
	case <-entered:
	case <-turn.ctx.Done():
		t.Fatal("cancelled call did not release capacity")
	}
	turn.stopAsks()
	if len(r.calls) != maxToolCalls+1 {
		t.Fatalf("calls %v", r.calls)
	}
	if len(turn.calls) != 0 {
		t.Fatalf("pending calls %v", turn.calls)
	}
	select {
	case b := <-p.out:
		t.Fatalf("cancelled call replied: %s", b)
	default:
	}
}

func TestDynamicToolCompletionCancelsCall(t *testing.T) {
	for _, turnID := range []string{"turn", "child-turn"} {
		t.Run(turnID, func(t *testing.T) {
			entered, cancelled := make(chan struct{}), make(chan struct{})
			r := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
				close(entered)
				<-ctx.Done()
				close(cancelled)
				return "late answer", nil
			}}
			turn, p := callingTurn(t, r)
			msgs, unsubscribe := turn.r.subscribe(turn.thread, "")
			defer unsubscribe()
			thread := turn.thread
			if turnID == "child-turn" {
				thread = "child"
				turn.r.route(message{Method: "item/completed", Params: json.RawMessage(
					`{"threadId":"parent","turnId":"turn","item":` + spawnOf("parent", "child") + `}`)})
				select {
				case <-msgs:
				case <-turn.ctx.Done():
					t.Fatal("spawn was not routed")
				}
			}
			request := toolRequest(0)
			request.Params = json.RawMessage(fmt.Sprintf(`{"threadId":%q,"turnId":%q,"callId":"call-0","namespace":"vandra","tool":"echo","arguments":{}}`, thread, turnID))
			turn.r.route(request)
			select {
			case m := <-msgs:
				turn.request(m)
			case <-turn.ctx.Done():
				t.Fatal("tool request was not routed")
			}
			select {
			case <-entered:
			case <-turn.ctx.Done():
				t.Fatal("call never entered")
			}
			turn.r.route(message{Method: "item/completed", Params: json.RawMessage(fmt.Sprintf(
				`{"threadId":%q,"turnId":%q,"item":{"type":"dynamicToolCall","id":"call-0","tool":"echo","status":"failed","success":false}}`, thread, turnID))})
			var completed message
			select {
			case completed = <-msgs:
			case <-turn.ctx.Done():
				t.Fatal("tool completion was not routed")
			}
			_, err := turn.handle(completed)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-cancelled:
			case <-turn.ctx.Done():
				t.Fatal("item completion did not cancel call")
			}
			turn.askers.Wait()
			if turn.ctx.Err() != nil {
				t.Fatal("turn ended")
			}
			if len(turn.calls) != 0 {
				t.Fatalf("pending calls %v", turn.calls)
			}
			select {
			case b := <-p.out:
				t.Fatalf("cancelled call replied: %s", b)
			default:
			}
		})
	}
}

func TestDynamicToolWithoutSubscriberGetsFailureResult(t *testing.T) {
	run, p := callingTurn(t, &recorder{})
	m := toolRequest(1)
	m.Params = json.RawMessage(`{"threadId":"unfollowed","callId":"call-1","namespace":"vandra","tool":"echo","arguments":{}}`)
	run.r.route(m)
	select {
	case b := <-p.out:
		var reply message
		if err := json.Unmarshal(b, &reply); err != nil || reply.Error != nil || !strings.Contains(string(reply.Result), `"success":false`) || !strings.Contains(string(reply.Result), "Error: ") {
			t.Fatalf("reply %s, %v", b, err)
		}
	case <-run.ctx.Done():
		t.Fatal("no refusal")
	}
}
