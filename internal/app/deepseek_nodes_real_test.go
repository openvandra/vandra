//go:build bridgereal

package app_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Sessions on two Nodes of one Network, reaching each other over the
// transport, use the Node's tools across them as on one: find and ask,
// start a session on the other Node and manage it there, and message
// one whose Node is out of reach for a while.
func TestRealDeepSeekSessionsWorkAcrossNodes(t *testing.T) {
	one, two := newDeepseekPair(t)
	const asker, far = "sessionaskeroneaaaaaaaaaaa", "sessionfartwoaaaaaaaaaaaaa"
	one.create("claude", asker)
	two.must("session.create", &apppb.CreateSession{Id: far, Agent: "codex", Title: "Far notes", Cwd: t.TempDir(), Permission: fullAccess["codex"]})
	two.ask(far, "For this project, the release name is KIWI42. Reply with the single word ok.")
	find := `Use session_list with scope network to find the session titled "Far notes", on the machine named two.`

	// Asked across: the answer comes back, and the far session is told
	// where the ask came from.
	farTurns := two.Session(far).GetTurns()
	from := one.ask(asker, find+" Ask it with session_send and reply true: What release name were you told? Answer with the name only. Then reply with exactly its answer.")
	one.mustCall(asker, from, "session_list", "session_send")
	if got := one.said(asker, from); !strings.Contains(got, "KIWI42") {
		t.Fatalf("asked across and said %q", got)
	}
	asks := one.sent(asker, apppb.MessageKind_MESSAGE_KIND_ASK)
	if len(asks) != 1 || asks[0].GetTo() != two.SessionURI(far) || asks[0].GetTarget().GetNode() != "two" || asks[0].GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_REPLIED {
		t.Fatalf("asks %v", asks)
	}
	if !anyItem(two.Items(far), func(it *apppb.Item) bool {
		u := it.GetUser().GetText()
		return strings.Contains(u, `node="one"`) && strings.Contains(u, `from="`+one.SessionURI(asker)+`"`)
	}) {
		t.Fatal("the far session was not told the ask came from node one")
	}

	// Read across.
	from = one.ask(asker, find+" Read its conversation with session_read and reply with the release name it was told.")
	one.mustCall(asker, from, "session_read")
	if got := one.said(asker, from); !strings.Contains(got, "KIWI42") {
		t.Fatalf("read across and said %q", got)
	}

	// Started across: a child on the other Node, under the session that
	// started it, renamed there at once.
	const starter = "sessionstartertwoaaaaaaaaa"
	two.create("codex", starter)
	from = two.ask(starter, "Use session_start with node one and agent claude to start one session there, prompt: Reply with the single word FARREADY. "+
		"Then rename that new session to Child on one with session_update. Then reply with exactly what the new session said.")
	two.mustCall(starter, from, "session_start", "session_update")
	if got := two.said(starter, from); !strings.Contains(got, "FARREADY") {
		t.Fatalf("started across and said %q", got)
	}
	var child *apppb.Session
	for _, s := range one.Sessions() {
		if s.GetParent() == two.SessionURI(starter) {
			child = s
		}
	}
	if child == nil || child.GetAgent() != "claude" || child.GetDepth() != 1 || child.GetTitle() != "Child on one" {
		t.Fatalf("child on one %v", child)
	}

	// Out of reach: the message waits, and is delivered once the other
	// Node is back.
	one.SetDown(true)
	from = one.ask(asker, find+" Send it, with session_send and no reply, the message: The review moved to Monday. Then reply with the status the tool returned.")
	one.mustCall(asker, from, "session_send")
	var waiting *apppb.Message
	for _, m := range one.sent(asker, apppb.MessageKind_MESSAGE_KIND_MESSAGE) {
		waiting = m
	}
	if waiting == nil || waiting.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
		t.Fatalf("message to an unreachable Node %v", waiting)
	}
	farTurns = two.Session(far).GetTurns()
	one.SetDown(false)
	one.until(2*time.Minute, "the waiting message to be delivered", func() bool {
		for _, m := range one.sent(asker, apppb.MessageKind_MESSAGE_KIND_MESSAGE) {
			if m.GetId() == waiting.GetId() {
				return m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_DELIVERED
			}
		}
		return false
	})
	two.until(3*time.Minute, "the far session to take it", func() bool {
		s := two.Session(far)
		return s.GetTurns() > farTurns && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE &&
			anyItem(two.Items(far), func(it *apppb.Item) bool { return strings.Contains(it.GetUser().GetText(), "Monday") })
	})
}

func anyItem(items []*apppb.Item, ok func(*apppb.Item) bool) bool {
	for _, it := range items {
		if ok(it) {
			return true
		}
	}
	return false
}
