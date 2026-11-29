package codex

import (
	"strings"
	"testing"
	"time"
)

// spawnOf is the call by which sender started receiver, as app-server
// sends it.
func spawnOf(sender, receiver string) string {
	return `{"type":"collabAgentToolCall","id":"call_` + receiver + `","tool":"spawnAgent","status":"completed","senderThreadId":"` + sender +
		`","receiverThreadIds":["` + receiver + `"],"prompt":"Look around","agentsStates":{"` + receiver + `":{"status":"pendingInit","message":null}}}`
}

func TestASubagentsRequestGoesToTheTurnThatStartedIt(t *testing.T) {
	p := &pipe{in: make(chan []byte, 8), out: make(chan []byte, 8), done: make(chan struct{})}
	r := newRPC(p)
	defer r.close()
	msgs, stop := r.subscribe("parent", "")
	defer stop()
	send := func(s string) { p.in <- []byte(s) }
	ask := func(id, thread string) string {
		return `{"id":` + id + `,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + thread + `","turnId":"t2","itemId":"c"}}`
	}
	// Before any call names it, a thread no one follows is refused.
	send(ask("1", "child"))
	select {
	case b := <-p.out:
		if !strings.Contains(string(b), `"id":1`) || !strings.Contains(string(b), "error") {
			t.Fatalf("reply %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no refusal")
	}
	send(`{"method":"item/completed","params":{"threadId":"parent","turnId":"t1","item":` + spawnOf("parent", "child") + `}}`)
	send(`{"method":"item/completed","params":{"threadId":"child","turnId":"t2","item":` +
		spawnOf("child", "grandchild") + `}}`)
	send(ask("2", "grandchild"))
	send(`{"method":"serverRequest/resolved","params":{"threadId":"grandchild","requestId":2}}`)
	var got []string
	for len(got) < 3 {
		select {
		case m := <-msgs:
			got = append(got, m.Method+string(m.ID))
		case b := <-p.out:
			t.Fatalf("refused: %s", b)
		case <-time.After(5 * time.Second):
			t.Fatalf("got %v", got)
		}
	}
	if want := "item/completed item/commandExecution/requestApproval2 serverRequest/resolved"; strings.Join(got, " ") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}
