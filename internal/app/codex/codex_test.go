package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// recorder is the Output of turns, rendering live items with show.
type recorder struct {
	mu           sync.Mutex
	live         []string
	asked        []*apppb.Request
	bound        []string
	handoffs     []string
	rollbacks    []string
	onBind       func(string)
	failBind     error
	failRollback error
	answer       string       // option chosen for every request
	reply        *app.Answer  // the answer to every request, if set
	replies      []app.Answer // answers to the first requests, before reply or answer
	applied      int          // calls to Applied
	moved        []string     // levels passed to Moved
	alive        atomic.Int64 // calls to Alive
	onLive       func()
	failLive     error
	commands     [][]*apppb.Command
	failCommands error
	limits       [][]*apppb.LimitWindow
	accounts     []*apppb.AgentAccount
	failAccount  error
	call         func(context.Context, string, json.RawMessage) (string, error)
	calls        []recordedCall
}

type recordedCall struct {
	tool string
	args json.RawMessage
}

func (r *recorder) Live(l app.Live) error {
	r.mu.Lock()
	if l.Item == nil {
		r.live = append(r.live, "drop:"+l.Replaces)
	} else {
		r.live = append(r.live, l.Item.GetId()+"="+show(l.Item))
	}
	f, fail := r.onLive, r.failLive
	r.mu.Unlock()
	if f != nil {
		f()
	}
	return fail
}

func (r *recorder) Ask(ctx context.Context, req *apppb.Request) (app.Answer, error) {
	r.mu.Lock()
	r.asked = append(r.asked, req)
	if len(r.replies) > 0 {
		ans := r.replies[0]
		r.replies = r.replies[1:]
		r.mu.Unlock()
		return ans, nil
	}
	r.mu.Unlock()
	if r.reply != nil {
		return *r.reply, nil
	}
	return app.Answer{Option: r.answer}, nil
}

func (r *recorder) Bind(native string) error {
	r.mu.Lock()
	if r.failBind != nil {
		err := r.failBind
		r.mu.Unlock()
		return err
	}
	r.bound = append(r.bound, native)
	fn := r.onBind
	r.mu.Unlock()
	if fn != nil {
		fn(native)
	}
	return nil
}

func (r *recorder) BindHandoff(native string) error {
	r.mu.Lock()
	if r.failBind != nil {
		err := r.failBind
		r.mu.Unlock()
		return err
	}
	r.bound = append(r.bound, native)
	r.handoffs = append(r.handoffs, native)
	fn := r.onBind
	r.mu.Unlock()
	if fn != nil {
		fn(native)
	}
	return nil
}

func (r *recorder) RollbackHandoff(previous string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rollbacks = append(r.rollbacks, previous)
	return r.failRollback
}

func (r *recorder) Submitted() {}

func (r *recorder) Applied() error {
	r.mu.Lock()
	r.applied++
	r.mu.Unlock()
	return nil
}

func (r *recorder) Alive() { r.alive.Add(1) }

func (r *recorder) Call(ctx context.Context, tool string, args json.RawMessage) (string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, recordedCall{tool: tool, args: append(json.RawMessage(nil), args...)})
	f := r.call
	r.mu.Unlock()
	if f != nil {
		return f(ctx, tool, args)
	}
	return "", errors.New("no tools")
}

func (r *recorder) Account(a *apppb.AgentAccount, _ *apppb.AgentRestrictions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts = append(r.accounts, a)
	return r.failAccount
}

func (r *recorder) Commands(list []*apppb.Command) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands = append(r.commands, list)
	return r.failCommands
}

func (r *recorder) Moved(level string) error {
	r.mu.Lock()
	r.moved = append(r.moved, level)
	r.mu.Unlock()
	return nil
}

func show(it *apppb.Item) string {
	switch k := it.GetKind().(type) {
	case *apppb.Item_Plan:
		var steps []string
		for _, st := range k.Plan.GetSteps() {
			steps = append(steps, st.GetText()+"/"+strings.TrimPrefix(st.GetStatus().String(), "PLAN_STATUS_"))
		}
		return fmt.Sprintf("plan:%v:%s", k.Plan.GetWhole(), strings.Join(steps, ","))
	case *apppb.Item_Usage:
		u := k.Usage
		return fmt.Sprintf("usage:%d/%d/%d/%d", u.GetInput(), u.GetCacheRead(), u.GetCacheWrite(), u.GetOutput())
	case *apppb.Item_User:
		out := "user:" + k.User.GetText()
		if n := len(k.User.GetImages()); n > 0 {
			out += fmt.Sprintf("[%d image]", n)
		}
		return out
	case *apppb.Item_Agent:
		return "agent:" + k.Agent.GetText()
	case *apppb.Item_Reasoning:
		return "think:" + k.Reasoning.GetText()
	case *apppb.Item_ToolCall:
		c := k.ToolCall
		out := fmt.Sprintf("call:%s:%s:%s:%s:%s", c.GetCallId(), c.GetTool(), c.GetKind(), c.GetTitle(), c.GetInput())
		for _, fc := range c.GetChanges() {
			out += fmt.Sprintf("[%s %s %q %s %v]", fc.GetKind(), fc.GetPath(), fc.GetDiff(), fc.GetMovePath(), fc.GetDiffTruncated())
		}
		return out
	case *apppb.Item_ToolResult:
		r := k.ToolResult
		out := fmt.Sprintf("result:%s:%v:%s", r.GetCallId(), r.GetError(), r.GetOutput())
		if r.GetRunning() {
			out = "running:" + out
		}
		if r.GetTask() != "" {
			out += "[task " + r.GetTask() + "]"
		}
		for _, im := range r.GetImages() {
			out += fmt.Sprintf("[image %q]", im.GetData())
		}
		return out
	case *apppb.Item_Compaction:
		return "compaction:" + k.Compaction.GetSummary()
	case *apppb.Item_Retry:
		return fmt.Sprintf("retry:%d:%s", k.Retry.GetAttempt(), k.Retry.GetError())
	case *apppb.Item_Interruption:
		return "interrupted:"
	case *apppb.Item_Task:
		return "task:" + k.Task.GetTask() + ":" + strings.TrimPrefix(k.Task.GetStatus().String(), "TASK_STATUS_")
	}
	return "?"
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

var session = app.SessionRef{ID: "s", Cwd: "/w"}

func TestTurnStreamsAndBindsTheThread(t *testing.T) {
	a, s := newServer(t)
	r := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.bound) != 1 || r.bound[0] != "thr-1" {
		t.Fatalf("bound %q", r.bound)
	}
	got := strings.Join(r.live, "|")
	for _, want := range []string{"u-turn-1=user:hi", "m-turn-1=agent:Hello"} {
		if !strings.Contains(got, want) {
			t.Fatalf("live %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "stray") {
		t.Fatalf("another turn's item shown: %q", got)
	}
	if r.live[len(r.live)-1] != "m-turn-1=agent:Hello" {
		t.Fatalf("last live %q", r.live)
	}
	// The next turn on this connection reuses the thread; a new connection
	// resumes it.
	bound := session
	bound.Native = "thr-1"
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.methods, ","); got != "initialize,account/read,thread/start,skills/list,config/read,turn/start,config/read,skills/list,config/read,turn/start,initialize,account/read,config/read,thread/read,thread/resume,skills/list,config/read,turn/start" {
		t.Fatalf("methods %s", got)
	}
}

func TestCommandApprovalAsksUser(t *testing.T) {
	for _, tc := range []struct{ option, decision string }{{optionAllow, "accept"}, {optionDeny, "decline"}} {
		a, s := newServer(t)
		r := &recorder{answer: tc.option}
		if err := a.Turn(ctx(t), session, app.Prompt{Text: "ls"}, r); err != nil {
			t.Fatal(err)
		}
		p := r.asked[0].GetPermission()
		if len(r.asked) != 1 || !strings.HasPrefix(r.asked[0].GetCall(), "call-") || p.GetTool() != shellTool || p.GetTitle() != "ls" || !strings.Contains(p.GetInput(), `"reason":"list"`) ||
			p.GetDetail() != "list" || len(p.GetOptions()) != 3 {
			t.Fatalf("asked %v", r.asked)
		}
		if len(s.answers) != 1 || s.answers[0] != `{"decision":"`+tc.decision+`"}` || len(s.steers) != 0 {
			t.Fatalf("%s: answered %q, steered %v", tc.option, s.answers, s.steers)
		}
		got := strings.Join(r.live, "|")
		if !strings.Contains(got, `call-turn-1=call:call-turn-1:shell:TOOL_KIND_SEARCH:ls:{"command":"ls"}`) ||
			!strings.Contains(got, "call-turn-1/result=result:call-turn-1:false:a.txt\n") {
			t.Fatalf("live %q", got)
		}
	}
}

func TestDenyAndStopEndsTheTurn(t *testing.T) {
	a, s := newServer(t)
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "ls"}, &recorder{answer: optionStop}); err != nil {
		t.Fatalf("a turn the user stopped failed: %v", err)
	}
	if len(s.answers) != 1 || s.answers[0] != `{"decision":"cancel"}` {
		t.Fatalf("answered %q", s.answers)
	}
}

// Codex takes no message with a refusal; it comes as the user's input to
// the turn, before the refusal.
func TestDenialMessageSteersTheTurn(t *testing.T) {
	a, s := newServer(t)
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "ls"}, &recorder{reply: &app.Answer{Option: optionDeny, Message: "not there"}}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steers) != 1 || s.steers[0]["expectedTurnId"] != "turn-1" || !strings.Contains(fmt.Sprint(s.steers[0]["input"]), "not there") {
		t.Fatalf("steered %v", s.steers)
	}
	if i := slices.Index(s.methods, "turn/steer"); i < 0 || len(s.answers) != 1 || s.answers[0] != `{"decision":"decline"}` {
		t.Fatalf("methods %q, answered %q", s.methods, s.answers)
	}
}

func TestBroaderRequestsAreRefused(t *testing.T) {
	a, s := newServer(t)
	r := &recorder{answer: optionAllow}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "network"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.asked) != 0 {
		t.Fatalf("asked the user %v", r.asked)
	}
	if len(s.answers) != 2 || s.answers[0] != `{"decision":"decline"}` || s.answers[1] != `{"answers":{}}` {
		t.Fatalf("answered %q", s.answers)
	}
}

func TestEventsThatShowNothingAreSignsOfLife(t *testing.T) {
	a, _ := newServer(t)
	r := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "quiet"}, r); err != nil {
		t.Fatal(err)
	}
	if n := r.alive.Load(); n < 4 {
		t.Fatalf("%d signs of life", n)
	}
}

// A follower sees Codex retry its model until the turn goes on, and a
// command's output as it prints, before the command ends.
func TestRetriesAndCommandOutputAreLive(t *testing.T) {
	a, _ := newServer(t)
	r := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "flaky"}, r); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range r.live {
		if strings.HasPrefix(l, "turn-1/retry") || strings.HasPrefix(l, "drop:") || strings.Contains(l, "result:") {
			got = append(got, l)
		}
	}
	want := []string{
		"turn-1/retry=retry:1:stream disconnected",
		"drop:turn-1/retry",
		"call-turn-1/result=running:result:call-turn-1:false:one\n",
		"call-turn-1/result=running:result:call-turn-1:false:one\ntwo\n",
		"call-turn-1/result=result:call-turn-1:false:one\ntwo\n",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("live\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestQuestionsAskUser(t *testing.T) {
	a, s := newServer(t)
	r := &recorder{reply: &app.Answer{Answers: []*apppb.QuestionAnswer{
		{QuestionId: "db", Choices: []string{"Postgres"}}, {QuestionId: "name", Text: "vandra"},
	}}}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "question"}, r); err != nil {
		t.Fatal(err)
	}
	q := r.asked[0].GetQuestions().GetQuestions()
	if len(q) != 2 || q[0].GetId() != "db" || !q[0].GetOther() || q[0].GetChoices()[1].GetDescription() != "A server" ||
		len(q[1].GetChoices()) != 0 || !q[1].GetOther() {
		t.Fatalf("asked %v", r.asked)
	}
	r.reply = &app.Answer{Message: "you choose"}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "question"}, r); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	want := []string{`{"answers":{"db":{"answers":["Postgres"]},"name":{"answers":["vandra"]}}}`, `{"answers":{}}`}
	if !slices.Equal(s.answers, want) {
		t.Fatalf("answered %q", s.answers)
	}
}

func TestCancelInterruptsTurn(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		want   error
	}{{"hang", context.Canceled}, {"finish-anyway", nil}} {
		a, _ := newServer(t)
		c, cancel := context.WithCancel(ctx(t))
		r := &recorder{onLive: cancel}
		if err := a.Turn(c, session, app.Prompt{Text: tc.prompt}, r); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v, want %v", tc.prompt, err, tc.want)
		}
	}
}

func TestFailedTurnAndOldCodex(t *testing.T) {
	a, _ := newServer(t)
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "fail"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "model unavailable") {
		t.Fatalf("failed turn: %v", err)
	}
	a, s := newServer(t)
	s.userAgent = "vandra/0.162.9 (test)"
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "0.163.0") {
		t.Fatalf("old codex: %v", err)
	}
}

func TestThreadWithWiderSandboxIsRefused(t *testing.T) {
	for _, sandbox := range []map[string]any{
		{"type": "dangerFullAccess"},
		{"type": "workspaceWrite", "networkAccess": true},
		{"type": "workspaceWrite", "writableRoots": []any{"/"}},
	} {
		a, s := newServer(t)
		s.sandbox = sandbox
		r := &recorder{}
		if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r); !errors.Is(err, errPolicy) || len(r.bound) != 0 {
			t.Fatalf("%v: %v, bound %q", sandbox, err, r.bound)
		}
	}
}

func (r *recorder) Limits(w []*apppb.LimitWindow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.limits = append(r.limits, w)
	return nil
}
