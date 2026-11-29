//go:build bridgereal

package app_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// These tests have the real Claude Code and Codex, on DeepSeek, use the
// Node's own tools to find, read, message, ask and manage each other's
// sessions, and check what the Node keeps of it.

// called are the Node tools session id's agent called since item from,
// by their names without the agent's prefix.
func (n *deepseekNode) called(id string, from int) []string {
	var out []string
	for _, it := range n.Items(id)[from:] {
		if c := it.GetToolCall(); c != nil && strings.Contains(c.GetTool(), "session_") {
			out = append(out, c.GetTool()[strings.Index(c.GetTool(), "session_"):])
		}
	}
	return out
}

// results are the outputs of the calls of tool session id's agent made
// since item from.
func (n *deepseekNode) results(id string, from int, tool string) []string {
	calls := map[string]bool{}
	var out []string
	for _, it := range n.Items(id)[from:] {
		if c := it.GetToolCall(); c != nil && strings.HasSuffix(c.GetTool(), tool) {
			calls[c.GetCallId()] = true
		}
		if r := it.GetToolResult(); r != nil && calls[r.GetCallId()] {
			out = append(out, r.GetOutput())
		}
	}
	return out
}

func (n *deepseekNode) mustCall(id string, from int, tools ...string) {
	n.t.Helper()
	got := n.called(id, from)
	for _, tool := range tools {
		if !slices.Contains(got, tool) {
			n.t.Fatalf("%s did not call %s; it called %q and said %q", id, tool, got, n.said(id, from))
		}
	}
}

// sent are the messages of kind session id sent.
func (n *deepseekNode) sent(id string, kind apppb.MessageKind) []*apppb.Message {
	var out []*apppb.Message
	for _, m := range n.Messages() {
		if m.GetSession() == id && m.GetKind() == kind {
			out = append(out, m)
		}
	}
	return out
}

// carried says whether one of session id's turns after after carried
// message m.
func (n *deepseekNode) carried(id string, after int64, m *apppb.Message) bool {
	s := n.Session(id)
	for i := after + 1; i <= s.GetTurns(); i++ {
		for _, c := range n.Turn(id, i).GetMessages() {
			if c == m.GetId() || strings.HasSuffix(c, m.GetId()) {
				return true
			}
		}
	}
	return false
}

// ask runs prompt as a turn of session id and waits for it to end well.
func (n *deepseekNode) ask(id, prompt string) (from int) {
	n.t.Helper()
	from = len(n.Items(id))
	turns := n.Session(id).GetTurns()
	n.send(id, prompt)
	n.completed(id, n.idleAfter(id, turns+1))
	return from
}

// One session finds another, reads it, messages it, asks it and waits for
// its answer, each way between the two agents.
func TestRealDeepSeekSessionsMessageEachOther(t *testing.T) {
	n := newDeepseekNode(t)
	for i, pair := range [][2]string{{"claude", "codex"}, {"codex", "claude"}} {
		t.Run(pair[0]+" messages "+pair[1], func(t *testing.T) {
			asker := fmt.Sprintf("sessionasker%caaaaaaaaaaaaa", 'b'+i)
			notes := fmt.Sprintf("sessionnotes%caaaaaaaaaaaaa", 'b'+i)
			title := fmt.Sprintf("Notes %c", 'B'+i)
			word := fmt.Sprintf("MANGO%d", 7+i)
			n.create(pair[0], asker)
			n.must("session.create", &apppb.CreateSession{Id: notes, Agent: pair[1], Title: title, Cwd: t.TempDir(), Permission: fullAccess[pair[1]]})
			n.ask(notes, "For this project, the release name is "+word+". Reply with the single word ok.")
			find := fmt.Sprintf("Use session_list with scope node to find the session titled %q.", title)

			// Read: the asker learns what the other holds; the other is not told.
			notesTurns := n.Session(notes).GetTurns()
			from := n.ask(asker, find+" Read its conversation with session_read and reply with the release name it was told.")
			n.mustCall(asker, from, "session_list", "session_read")
			if got := n.said(asker, from); !strings.Contains(got, word) {
				t.Fatalf("read and said %q", got)
			}
			if got := n.Session(notes).GetTurns(); got != notesTurns {
				t.Fatalf("reading it ran %d turns of it", got-notesTurns)
			}

			// Message: delivered, and the idle session takes it in a turn of
			// its own.
			from = n.ask(asker, find+" Send it, with session_send and no reply, the message: Note that the meeting moved to Friday. Then reply with the single word sent.")
			n.mustCall(asker, from, "session_send")
			msgs := n.sent(asker, apppb.MessageKind_MESSAGE_KIND_MESSAGE)
			if len(msgs) != 1 || !strings.HasSuffix(msgs[0].GetTo(), notes) {
				t.Fatalf("messages %v", msgs)
			}
			n.until(3*time.Minute, "the message to be taken in a turn", func() bool {
				s := n.Session(notes)
				return s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && n.carried(notes, notesTurns, msgs[0])
			})
			if st := n.sent(asker, apppb.MessageKind_MESSAGE_KIND_MESSAGE)[0].GetStatus(); st != apppb.MessageStatus_MESSAGE_STATUS_DELIVERED {
				t.Fatalf("message %v", st)
			}

			// Ask: the answer comes back as the tool's result.
			from = n.ask(asker, find+" Ask it with session_send and reply true: What release name were you told? Answer with the name only. Then reply with exactly its answer.")
			n.mustCall(asker, from, "session_send")
			if got := n.said(asker, from); !strings.Contains(got, word) {
				t.Fatalf("asked and said %q", got)
			}
			asks := n.sent(asker, apppb.MessageKind_MESSAGE_KIND_ASK)
			if len(asks) != 1 || asks[0].GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_REPLIED || !strings.Contains(asks[0].GetReply(), word) {
				t.Fatalf("asks %v", asks)
			}

			// Ask and wait: the answer is slow, so the asker waits for it with
			// session_wait, and gets it there alone, not again as a message.
			from = n.ask(asker, find+" Ask it with session_send, reply true and wait_seconds 1: Run the shell command `sleep 25 && echo wait-ok`, then answer with exactly what it printed. "+
				"Its status will be working: then call session_wait with timeout_seconds 180 and reply with exactly its answer.")
			n.mustCall(asker, from, "session_send", "session_wait")
			if got := n.said(asker, from); !strings.Contains(got, "wait-ok") {
				t.Fatalf("waited and said %q", got)
			}
			asks = n.sent(asker, apppb.MessageKind_MESSAGE_KIND_ASK)
			last := asks[len(asks)-1]
			for _, a := range asks {
				if a.GetCreatedMs() > last.GetCreatedMs() {
					last = a
				}
			}
			if last.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_REPLIED || !last.GetTaken() {
				t.Fatalf("waited ask %v", last)
			}

			// Ask and go on: the answer comes later, as a message the idle
			// asker takes in a turn of its own.
			turns := n.Session(asker).GetTurns()
			from = n.ask(asker, find+" Ask it with session_send, reply true and wait_seconds 1: Run the shell command `sleep 25 && echo late-ok`, then answer with exactly what it printed. "+
				"Do not wait for the answer and do not call session_wait: reply with the single word asked. When its answer reaches you later, reply with exactly that answer.")
			n.mustCall(asker, from, "session_send")
			if slices.Contains(n.called(asker, from), "session_wait") {
				t.Fatal("waited when told not to")
			}
			n.until(4*time.Minute, "the late answer to reach the asker", func() bool {
				s := n.Session(asker)
				return s.GetTurns() > turns+1 && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && strings.Contains(n.said(asker, from), "late-ok")
			})
			replies := n.sent(notes, apppb.MessageKind_MESSAGE_KIND_REPLY)
			if !slices.ContainsFunc(replies, func(r *apppb.Message) bool { return n.carried(asker, turns+1, r) }) {
				t.Fatalf("no turn of the asker carried a reply of %v", replies)
			}
		})
	}
}

// A session renames, stops and archives a child it started at once; a
// session it did not start it changes only once the user allows it.
func TestRealDeepSeekSessionsManageOthers(t *testing.T) {
	n := newDeepseekNode(t)
	for i, pair := range [][2]string{{"claude", "codex"}, {"codex", "claude"}} {
		t.Run(pair[0]+" manages "+pair[1], func(t *testing.T) {
			parent := fmt.Sprintf("sessionmanager%caaaaaaaaaaa", 'b'+i)
			other := fmt.Sprintf("sessionother%caaaaaaaaaaaaa", 'b'+i)
			n.create(pair[0], parent)
			otherTitle := fmt.Sprintf("Other %c", 'B'+i)
			n.must("session.create", &apppb.CreateSession{Id: other, Agent: pair[1], Title: otherTitle, Cwd: t.TempDir(), Permission: fullAccess[pair[1]]})

			from := n.ask(parent, fmt.Sprintf("Start one %s session with session_start, prompt: Reply with the single word READY. "+
				"Then rename that new session to Renamed child with session_update. Then reply with the single word done.", pair[1]))
			n.mustCall(parent, from, "session_start", "session_update")
			var child *apppb.Session
			for _, s := range n.Sessions() {
				if strings.HasSuffix(s.GetParent(), parent) {
					child = s
				}
			}
			if child == nil || child.GetTitle() != "Renamed child" {
				t.Fatalf("child %v", child)
			}
			cid := child.GetId()

			// Stopped at once: it is the parent's own child.
			n.ask(parent, "Send the session you started, with session_send and no reply, the message: Run the shell command `sleep 300`, then reply done. Then reply with the single word sent.")
			n.until(2*time.Minute, "the child to run its command", func() bool { return n.state(cid) == apppb.SessionState_SESSION_STATE_RUNNING })
			if st := n.state(cid); st != apppb.SessionState_SESSION_STATE_RUNNING {
				t.Fatalf("the child is %v before it is stopped", st)
			}
			from = n.ask(parent, "Stop the running turn of the session you started with session_stop. Then reply with the single word stopped.")
			n.mustCall(parent, from, "session_stop")
			n.until(time.Minute, "the child to stop", func() bool { return n.state(cid) == apppb.SessionState_SESSION_STATE_IDLE })
			if st := n.Session(cid).GetLastTurn().GetStatus(); st != apppb.TurnStatus_TURN_STATUS_CANCELLED {
				t.Fatalf("stopped child ended %v after %d turns; the parent said %q, its stop returned %q; the child said %q",
					st, n.Session(cid).GetTurns(), n.said(parent, from), n.results(parent, from, "session_stop"), n.said(cid, 0))
			}

			// Archived at once: out of the lists, kept.
			from = n.ask(parent, "Archive the session you started with session_archive. Then reply with the single word archived.")
			n.mustCall(parent, from, "session_archive")
			if c := n.Session(cid); c == nil || !c.GetUnlisted() {
				t.Fatalf("archived child %v", c)
			}

			// A session it did not start: the user is asked, and denying
			// leaves it as it was.
			rename := fmt.Sprintf("Use session_list with scope node to find the session titled %q, then rename it to Hijacked with session_update. Then reply with what the tool returned.", otherTitle)
			turns := n.Session(parent).GetTurns()
			from = len(n.Items(parent))
			n.send(parent, rename)
			n.answerConsent(parent, "deny")
			n.completed(parent, n.idleAfter(parent, turns+1))
			if got := n.Session(other).GetTitle(); got != otherTitle {
				t.Fatalf("denied rename left the title %q", got)
			}
			n.mustCall(parent, from, "session_update")

			// Allowing it lets the change through.
			turns = n.Session(parent).GetTurns()
			n.send(parent, rename)
			n.answerConsent(parent, "allow")
			n.completed(parent, n.idleAfter(parent, turns+1))
			if got := n.Session(other).GetTitle(); got != "Hijacked" {
				t.Fatalf("allowed rename left the title %q", got)
			}
		})
	}
}

// answerConsent waits for session id's turn to ask the user to let it
// act on another session, and answers it with option.
func (n *deepseekNode) answerConsent(id, option string) {
	n.t.Helper()
	var req *apppb.Request
	from := len(n.Items(id)) - 1
	deadline := time.Now().Add(3 * time.Minute)
	for req == nil {
		for _, r := range n.Requests() {
			if r.GetSessionId() == id && r.GetPermission().GetNode() && r.GetAnswer() == nil {
				req = r
			}
		}
		if req != nil {
			break
		}
		if time.Now().After(deadline) {
			var calls []string
			for _, it := range n.Items(id)[max(0, from-2):] {
				if c := it.GetToolCall(); c != nil {
					calls = append(calls, c.GetTool()+" "+c.GetInput())
				}
				if r := it.GetToolResult(); r != nil {
					calls = append(calls, "-> "+r.GetOutput())
				}
			}
			n.t.Fatalf("%s did not ask the user; it is %v, its requests %v; it called %q and said %q",
				id, n.state(id), n.Requests(), calls, n.said(id, max(0, from-2)))
		}
		time.Sleep(250 * time.Millisecond)
	}
	if t := req.GetPermission().GetTitle(); !strings.Contains(t, "wants to") {
		n.t.Fatalf("consent asked %q", t)
	}
	n.must("request.answer", &apppb.AnswerRequest{RequestId: req.GetId(), OptionId: option})
}
