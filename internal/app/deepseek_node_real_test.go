//go:build bridgereal

package app_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/app/codex"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// These tests run a Node with the real Claude Code and Codex, both on
// DeepSeek through their own configuration, and watch what the Node
// keeps of their sessions: states, turns, queue, steering, cancelling,
// background work, subagents, child sessions and a restart.

const deepseekResponses = "https://api.deepseek.com/v1"

// deepseekNode is a Node whose Claude Code and Codex use DeepSeek.
type deepseekNode struct {
	*app.RealNode
	t         *testing.T
	ctx       context.Context
	claude    *claude.Agent
	codex     *codex.Agent
	holds     string
	codexHome string
}

// deepseekEnv points the agents' own configuration at DeepSeek, in a
// throwaway home, and returns the home.
func deepseekEnv(t *testing.T) string {
	t.Helper()
	key := deepseekKey(t)
	h := home(t)
	for _, e := range baseEnv(h) {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	t.Setenv("IS_SANDBOX", "1")
	t.Setenv("ANTHROPIC_BASE_URL", deepseekAnthropic)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", key)
	t.Setenv("ANTHROPIC_MODEL", deepseekModel)
	t.Setenv("ANTHROPIC_SMALL_FAST_MODEL", deepseekModel)
	return h
}

// prepared is a Node's agents' own directories under h, named name.
func prepared(t *testing.T, ctx context.Context, h, name string) *deepseekNode {
	t.Helper()
	n := &deepseekNode{t: t, ctx: ctx, holds: filepath.Join(h, name, "holds"), codexHome: filepath.Join(h, name, "codex")}
	for _, d := range []string{n.holds, n.codexHome} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf("model = %q\nmodel_provider = \"deepseek\"\n[model_providers.deepseek]\nname = \"DeepSeek\"\nbase_url = %q\nwire_api = \"responses\"\nenv_key = \"DEEPSEEK_API_KEY\"\n", deepseekModel, deepseekResponses)
	if err := os.WriteFile(filepath.Join(n.codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	n.agents()
	return n
}

func deepseekContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func newDeepseekNode(t *testing.T) *deepseekNode {
	t.Helper()
	h := deepseekEnv(t)
	ctx := deepseekContext(t)
	n := prepared(t, ctx, h, "node")
	n.RealNode = app.NewRealNode(t, ctx, filepath.Join(h, "node", "vandra"), n.offered()...)
	return n
}

// newDeepseekPair runs two such Nodes, "one" and "two", of one Network.
func newDeepseekPair(t *testing.T) (one, two *deepseekNode) {
	t.Helper()
	h := deepseekEnv(t)
	ctx := deepseekContext(t)
	one, two = prepared(t, ctx, h, "one"), prepared(t, ctx, h, "two")
	one.RealNode, two.RealNode = app.NewRealNodePair(t, ctx, filepath.Join(h, "one", "vandra"), filepath.Join(h, "two", "vandra"), one.offered(), two.offered())
	return one, two
}

// agents makes the agents a Node starting now has.
func (n *deepseekNode) agents() {
	n.t.Helper()
	c, err := claude.New("")
	if err != nil {
		n.t.Fatal(err)
	}
	c.Holds = n.holds
	x := &codex.Agent{Command: "codex", Home: n.codexHome, EngineState: n.t.TempDir()}
	n.claude, n.codex = c, x
	n.t.Cleanup(c.Close)
	n.t.Cleanup(x.Close)
}

func (n *deepseekNode) offered() []app.Offered {
	return []app.Offered{{ID: "claude", Name: "Claude Code", Agent: n.claude}, {ID: "codex", Name: "Codex", Agent: n.codex}}
}

// restart stops the Node for a while, as for an update, and starts the
// next.
func (n *deepseekNode) restart() {
	n.Stop(app.ErrDetached)
	n.claude.Detach()
	n.codex.Close()
	n.agents()
	n.Restart(app.ErrDetached, n.offered()...)
}

var fullAccess = map[string]string{"claude": "bypassPermissions", "codex": "full"}

func (n *deepseekNode) create(agent, id string) {
	n.t.Helper()
	n.must("session.create", &apppb.CreateSession{Id: id, Agent: agent, Title: agent, Cwd: n.t.TempDir(), Permission: fullAccess[agent]})
}

func (n *deepseekNode) must(name string, m proto.Message) {
	n.t.Helper()
	if err := n.Do(name, m); err != nil {
		n.t.Fatalf("%s: %v", name, err)
	}
}

func (n *deepseekNode) send(id, text string) {
	n.t.Helper()
	n.must("session.send", &apppb.SendMessage{SessionId: id, Text: text})
}

// until waits up to d for ok, saying what it waited for if it never is.
func (n *deepseekNode) until(d time.Duration, what string, ok func() bool) {
	n.t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) || n.ctx.Err() != nil {
			n.t.Fatalf("waited %s for %s", d, what)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (n *deepseekNode) state(id string) apppb.SessionState { return n.Session(id).GetState() }

// idleAfter waits for session id to have run turns turns and be idle.
func (n *deepseekNode) idleAfter(id string, turns int64) *apppb.Session {
	n.t.Helper()
	n.until(4*time.Minute, fmt.Sprintf("%s idle after turn %d", id, turns), func() bool {
		s := n.Session(id)
		return s.GetTurns() >= turns && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	})
	return n.Session(id)
}

// running waits for session id's turn to have a tool call under way, one
// shown live or recorded since item from.
func (n *deepseekNode) running(id string, from int) {
	n.t.Helper()
	n.until(2*time.Minute, id+" to run a command", func() bool {
		if n.state(id) != apppb.SessionState_SESSION_STATE_RUNNING {
			return false
		}
		items := n.Items(id)
		return hasCall(n.Live(id)) || len(items) > from && hasCall(items[from:])
	})
}

func hasCall(items []*apppb.Item) bool {
	return slices.ContainsFunc(items, func(it *apppb.Item) bool { return it.GetToolCall() != nil })
}

// said is what the agent said in session id since item from.
func (n *deepseekNode) said(id string, from int) string {
	var b strings.Builder
	for _, it := range n.Items(id)[from:] {
		if a := it.GetAgent(); a != nil {
			b.WriteString(a.GetText() + "\n")
		}
	}
	return b.String()
}

func (n *deepseekNode) completed(id string, s *apppb.Session) {
	n.t.Helper()
	if st := s.GetLastTurn().GetStatus(); st != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		n.t.Fatalf("%s's last turn %v %q", id, st, s.GetLastTurn().GetError())
	}
}

// Each agent's session runs a turn to its end, keeps the next message
// queued behind a running one, takes a message into the running turn,
// and stops when cancelled.
func TestRealDeepSeekNodeRunsEachAgentsTurns(t *testing.T) {
	n := newDeepseekNode(t)
	for i, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			id := fmt.Sprintf("sessionturns%caaaaaaaaaaaaa", 'b'+i)
			n.create(agent, id)

			n.send(id, "Run the shell command `echo vandra-ok` and reply with exactly what it printed.")
			n.until(time.Minute, "the turn to start", func() bool {
				return n.state(id) != apppb.SessionState_SESSION_STATE_IDLE || n.Session(id).GetTurns() > 0
			})
			s := n.idleAfter(id, 1)
			n.completed(id, s)
			if got := n.said(id, 0); !strings.Contains(got, "vandra-ok") {
				t.Fatalf("said %q", got)
			}
			turn := n.Turn(id, 1)
			if turn.GetEndedMs() == 0 || turn.GetUsage().GetOutput() == 0 {
				t.Fatalf("turn record %v", turn)
			}
			if !hasCall(n.Items(id)) {
				t.Fatal("no tool call in the transcript")
			}

			// Queued behind a running turn, then run after it.
			from := len(n.Items(id))
			n.send(id, slowTask)
			n.running(id, from)
			n.send(id, "Reply with the single word QUEUEDTWO.")
			if q := n.Queue(id); len(q) != 1 {
				t.Fatalf("queue %v", q)
			}
			s = n.idleAfter(id, 3)
			n.completed(id, s)
			if got := n.said(id, from); !strings.Contains(got, "QUEUEDTWO") {
				t.Fatalf("the queued message's turn said %q", got)
			}

			// Steered: the running turn takes the words, no new turn.
			from = len(n.Items(id))
			n.send(id, slowTask)
			n.running(id, from)
			n.must("session.send", &apppb.SendMessage{SessionId: id, Text: "One more thing: end your final reply with the word " + steerWord + ".", Steer: true})
			s = n.idleAfter(id, 4)
			n.completed(id, s)
			if s.GetTurns() != 4 {
				t.Fatalf("steering ran a turn of its own: %d turns", s.GetTurns())
			}
			if got := n.said(id, from); !strings.Contains(got, steerWord) {
				t.Fatalf("the steered turn said %q", got)
			}

			// Cancelled while its command runs.
			from = len(n.Items(id))
			n.send(id, "Run the shell command `sleep 300` and then reply done.")
			n.running(id, from)
			n.must("turn.cancel", &apppb.CancelTurn{SessionId: id})
			n.until(time.Minute, "the cancelled turn to end", func() bool { return n.state(id) == apppb.SessionState_SESSION_STATE_IDLE })
			if st := n.Session(id).GetLastTurn().GetStatus(); st != apppb.TurnStatus_TURN_STATUS_CANCELLED {
				t.Fatalf("cancelled turn ended %v", st)
			}
			// And the session goes on after it.
			n.send(id, "Reply with the single word AFTERCANCEL.")
			s = n.idleAfter(id, 6)
			n.completed(id, s)
		})
	}
}

// waitBackground waits for session id to show a background task of kind,
// and returns it.
func (n *deepseekNode) waitBackground(id string, kind apppb.ToolKind) *apppb.BackgroundTask {
	n.t.Helper()
	var got *apppb.BackgroundTask
	n.until(2*time.Minute, fmt.Sprintf("%s to show a %v background task", id, kind), func() bool {
		for _, b := range n.Session(id).GetBackground() {
			if b.GetKind() == kind {
				got = b
				return true
			}
		}
		return false
	})
	return got
}

// wokeWith waits for a turn Claude Code began on its own in session id to
// say want, and for the session to show no background work.
func (n *deepseekNode) wokeWith(id string, after int64, from int, want string) {
	n.t.Helper()
	n.until(5*time.Minute, id+" to wake and say "+want, func() bool {
		s := n.Session(id)
		return s.GetTurns() > after && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && strings.Contains(n.said(id, from), want)
	})
	s := n.Session(id)
	woken := false
	for i := after + 1; i <= s.GetTurns(); i++ {
		woken = woken || n.Turn(id, i).GetWoken()
	}
	if !woken {
		n.t.Fatalf("no turn after %d is recorded as woken", after)
	}
	n.until(time.Minute, id+" to show no background work", func() bool { return len(n.Session(id).GetBackground()) == 0 })
}

// Claude Code's background command and background subagent show as the
// session's background work while they run; each, ending, wakes Claude
// Code, and the Node follows the turn it begins, the subagent's across a
// Node restart.
func TestRealDeepSeekNodeFollowsClaudeCodesBackgroundWork(t *testing.T) {
	n := newDeepseekNode(t)
	id := "sessionbackgroundaaaaaaaaa"
	n.create("claude", id)

	n.send(id, "Run the shell command `sleep 30 && echo bg-shell-done` with the Bash tool with run_in_background set to true. "+
		"Do not wait for it: reply with the single word started. When it finishes, reply with exactly what it printed.")
	s := n.idleAfter(id, 1)
	n.completed(id, s)
	task := n.waitBackground(id, apppb.ToolKind_TOOL_KIND_EXECUTE)
	t.Logf("background command %q", task.GetTitle())
	n.wokeWith(id, 1, 0, "bg-shell-done")

	turns := n.Session(id).GetTurns()
	from := len(n.Items(id))
	n.send(id, "Use the Agent tool with run_in_background set to true to start one general-purpose subagent that runs the shell command "+
		"`sleep 45 && echo bg-agent-done` in the foreground and reports exactly what it printed. Do not wait for it: reply with the single word started. "+
		"When it reports back, reply with exactly what it printed.")
	s = n.idleAfter(id, turns+1)
	n.completed(id, s)
	task = n.waitBackground(id, apppb.ToolKind_TOOL_KIND_DELEGATE)
	t.Logf("background subagent %q", task.GetTitle())
	n.restart()
	// The next Node shows the work still running, then follows the turn it
	// ends in.
	n.waitBackground(id, apppb.ToolKind_TOOL_KIND_DELEGATE)
	n.wokeWith(id, turns+1, from, "bg-agent-done")
}

// Codex's subagent shows as a hand-off in its session's transcript, and
// the turn waits for what it reports.
func TestRealDeepSeekNodeShowsCodexsSubagent(t *testing.T) {
	n := newDeepseekNode(t)
	id := "sessioncodexagentaaaaaaaaa"
	n.create("codex", id)
	n.send(id, "Spawn exactly one subagent with spawn_agent, telling it to run the shell command `echo child-done` and report what it printed. "+
		"Wait for it with wait_agent, then reply with exactly what it reported.")
	s := n.idleAfter(id, 1)
	n.completed(id, s)
	items := n.Items(id)
	if !slices.ContainsFunc(items, func(it *apppb.Item) bool {
		return it.GetToolCall().GetKind() == apppb.ToolKind_TOOL_KIND_DELEGATE
	}) {
		t.Fatalf("no hand-off in %d items", len(items))
	}
	if got := n.said(id, 0); !strings.Contains(got, "child-done") {
		t.Fatalf("said %q", got)
	}
}

// A session starts another through the Node's tools: the child is a
// session of its own under the parent, runs, and its reply reaches the
// parent's turn. Each agent starts one of the other.
func TestRealDeepSeekNodeStartsChildSessions(t *testing.T) {
	n := newDeepseekNode(t)
	for i, pair := range [][2]string{{"claude", "codex"}, {"codex", "claude"}} {
		t.Run(pair[0]+" starts "+pair[1], func(t *testing.T) {
			id := fmt.Sprintf("sessionparent%caaaaaaaaaaaa", 'b'+i)
			n.create(pair[0], id)
			n.send(id, fmt.Sprintf("Use the session_create tool to start one %s session in this same directory, asking it to reply with the single word CHILDOK%d, "+
				"and wait for its reply. Then reply with exactly what it said.", pair[1], i))
			s := n.idleAfter(id, 1)
			n.completed(id, s)
			var child *apppb.Session
			for _, c := range n.Sessions() {
				if strings.HasSuffix(c.GetParent(), id) {
					child = c
				}
			}
			if child == nil {
				var calls []string
				for _, it := range n.Items(id) {
					if c := it.GetToolCall(); c != nil {
						calls = append(calls, c.GetTool()+" "+c.GetInput())
					}
				}
				t.Fatalf("no child session under the parent; it called %q and said %q", calls, n.said(id, 0))
			}
			if child.GetAgent() != pair[1] || child.GetDepth() != 1 {
				t.Fatalf("child %s of agent %s at depth %d", child.GetId(), child.GetAgent(), child.GetDepth())
			}
			c := n.idleAfter(child.GetId(), 1)
			n.completed(child.GetId(), c)
			want := fmt.Sprintf("CHILDOK%d", i)
			if got := n.said(child.GetId(), 0); !strings.Contains(got, want) {
				t.Fatalf("the child said %q", got)
			}
			if got := n.said(id, 0); !strings.Contains(got, want) {
				t.Fatalf("the parent said %q", got)
			}
		})
	}
}
