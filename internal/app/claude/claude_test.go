package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const sid = "sessionaaaaaaaaaaaaaaaaaaa"

type harness struct {
	t     *testing.T
	agent *Agent
	ref   app.SessionRef
	log   string
	// answer answers permission requests; nil leaves them waiting.
	answer   func(*apppb.Request) app.Answer
	outputMu sync.Mutex
	asked    []*apppb.Request
	bound    []string
	applied  int          // calls to Applied
	moved    []string     // levels passed to Moved
	alive    atomic.Int64 // calls to Alive
	commands [][]*apppb.Command
	accounts []*apppb.AgentAccount
	limits   [][]*apppb.LimitWindow
}

// recorder is the Output of one turn, rendering live items as
// "id[<replaced]=text".
type recorder struct {
	h       *harness
	got     []string
	live    func(app.Live)
	call    func(context.Context, string, json.RawMessage) (string, error)
	callsMu sync.Mutex
	calls   []recordedCall
}

func (r *recorder) Live(l app.Live) error {
	s := l.Item.GetId()
	if l.Replaces != "" {
		s += "<" + l.Replaces
	}
	if l.Item == nil {
		r.got = append(r.got, "drop:"+l.Replaces)
	} else {
		r.got = append(r.got, s+"="+show(l.Item))
	}
	if r.live != nil {
		r.live(l)
	}
	return nil
}

func (r *recorder) Bind(native string) error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.bound = append(r.h.bound, native)
	return nil
}

func (r *recorder) Submitted() {}

func (r *recorder) Applied() error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.applied++
	return nil
}

func (r *recorder) Alive() { r.h.alive.Add(1) }

type recordedCall struct {
	tool      string
	args      json.RawMessage
	cancelled bool
}

func (r *recorder) Call(ctx context.Context, tool string, args json.RawMessage) (string, error) {
	r.callsMu.Lock()
	index := len(r.calls)
	r.calls = append(r.calls, recordedCall{tool: tool, args: append(json.RawMessage(nil), args...)})
	r.callsMu.Unlock()
	text, err := "", errors.New("no tools")
	if r.call != nil {
		text, err = r.call(ctx, tool, args)
	}
	r.callsMu.Lock()
	r.calls[index].cancelled = ctx.Err() != nil
	r.callsMu.Unlock()
	return text, err
}

func (r *recorder) Account(a *apppb.AgentAccount, _ *apppb.AgentRestrictions) error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.accounts = append(r.h.accounts, a)
	return nil
}

func (r *recorder) Commands(list []*apppb.Command) error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.commands = append(r.h.commands, list)
	return nil
}

func (r *recorder) Moved(level string) error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.moved = append(r.h.moved, level)
	return nil
}

func (r *recorder) Ask(ctx context.Context, req *apppb.Request) (app.Answer, error) {
	r.h.outputMu.Lock()
	r.h.asked = append(r.h.asked, req)
	r.h.outputMu.Unlock()
	if r.h.answer == nil {
		<-ctx.Done()
		return app.Answer{}, ctx.Err()
	}
	return r.h.answer(req), nil
}

func newHarness(t *testing.T) *harness {
	projects, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	t.Setenv(fakeEnv, "1")
	t.Setenv(fakeProjects, projects)
	t.Setenv(fakeLog, log)
	// A Node under test keeps no Claude Code auth mode of its own: running
	// these inside a Claude Code session, whose CLAUDE_CODE_USE_* the launch
	// would inherit and the fake would log, must not change what a launch
	// does or how many the counting tests see.
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if v, ok := os.LookupEnv(k); ok {
			_ = os.Unsetenv(k)
			t.Cleanup(func() { _ = os.Setenv(k, v) })
		}
	}
	h := &harness{t: t, agent: &Agent{Command: os.Args[0], Projects: projects}, ref: app.SessionRef{ID: sid, Cwd: t.TempDir()}, log: log}
	t.Cleanup(func() { h.agent.Close() })
	return h
}

// askedYet says whether the turn has asked anything.
func (h *harness) askedYet() bool {
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	return len(h.asked) > 0
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

// turn runs a turn and returns the live items it emitted.
func (h *harness) turn(c context.Context, prompt string) ([]string, error) {
	r := &recorder{h: h}
	err := h.agent.Turn(c, h.ref, app.Prompt{Text: prompt}, r)
	return r.got, err
}

func (h *harness) logLines() []string {
	b, _ := os.ReadFile(h.log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// transcript projects the session's transcript as "kind:id:text", or
// "user:text" for prompts.
func (h *harness) transcript() []string { return h.transcriptOf(h.ref) }

// userIDs are the ids of the user's messages in the transcript.
func (h *harness) userIDs() []string {
	data, err := os.ReadFile(h.agent.TranscriptPath(h.ref))
	if err != nil {
		h.t.Fatal(err)
	}
	var ids []string
	for _, line := range bytes.Split(data, []byte("\n")) {
		items, _ := h.agent.Project(line)
		for _, it := range items {
			if it.GetUser() != nil {
				ids = append(ids, it.GetId())
			}
		}
	}
	return ids
}

func (h *harness) transcriptOf(s app.SessionRef) []string {
	f, err := os.Open(h.agent.TranscriptPath(s))
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		items, _ := h.agent.Project(sc.Bytes())
		for _, it := range items {
			if it.GetUser() != nil {
				out = append(out, show(it))
			} else {
				kind, text, _ := strings.Cut(show(it), ":")
				out = append(out, kind+":"+it.GetId()+":"+text)
			}
		}
	}
	return out
}

func TestTurnStreamsTextAndMovesItToTranscriptID(t *testing.T) {
	h := newHarness(t)
	got, err := h.turn(ctx(t), "hi there")
	if err != nil {
		t.Fatal(err)
	}
	msg := strings.Split(got[0], "/")[0]
	if got[0] != msg+"/0=think:hmm" || !strings.HasSuffix(got[1], "<"+msg+"/0=think:hmm") {
		t.Fatalf("reasoning %q", got)
	}
	thought := strings.Split(got[1], "<")[0]
	text := got[2:]
	if text[len(text)-1] != "final-hi there<"+msg+"/1=agent:You said: hi there" {
		t.Fatalf("emitted %q", got)
	}
	for _, g := range text[:len(text)-1] {
		if !strings.HasPrefix(g, msg+"/1=agent:You") {
			t.Fatalf("partial %q of %q", g, got)
		}
	}
	tr := h.transcript()
	if len(tr) != 3 || tr[0] != "user:hi there" || tr[1] != "think:"+thought+":hmm" || tr[2] != "agent:final-hi there:You said: hi there" {
		t.Fatalf("transcript %q", tr)
	}
}

// A follower sees Claude Code retry a request and compact, each until it
// says it is done.
func TestRetryAndCompactionShowLive(t *testing.T) {
	h := newHarness(t)
	got, err := h.turn(ctx(t), "flaky")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"retry=retry:1/10:500:529:server_error", "compacting=compaction:", "drop:compacting", "drop:retry"}
	if !slices.Equal(got, want) {
		t.Fatalf("live %q, want %q", got, want)
	}
}

func TestPromptIsGivenAsTheUsersOwnTurn(t *testing.T) {
	h := newHarness(t)
	// The fake fails a turn whose input is not of human origin.
	if _, err := h.turn(ctx(t), "hi there"); err != nil {
		t.Fatal(err)
	}
}

func TestDormantRequiresStoppedProcess(t *testing.T) {
	h := newHarness(t)
	if !h.agent.Dormant(t.Context(), h.ref) {
		t.Fatal("a new session cannot wake")
	}
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	if h.agent.Dormant(t.Context(), h.ref) {
		t.Fatal("a resting process can wake")
	}
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if !h.agent.Dormant(t.Context(), h.ref) {
		t.Fatal("a stopped session cannot wake")
	}
}

func TestProcessOutlivesTurnsAndResumesAfterRestart(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"one", "two"} {
		if _, err := h.turn(ctx(t), p); err != nil {
			t.Fatal(err)
		}
	}
	h.agent.Close()
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects}
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	log := h.logLines()
	if len(log) != 2 || !strings.Contains(log[0], "--session-id="+native(app.SessionRef{ID: sid})) || !strings.Contains(log[1], "--resume="+native(app.SessionRef{ID: sid})) {
		t.Fatalf("launches %q", log)
	}
	if n := len(h.transcript()); n != 9 { // prompt, reasoning and reply per turn
		t.Fatalf("transcript has %d items", n)
	}
}

func TestCancelInterruptsTurn(t *testing.T) {
	h := newHarness(t)
	c, cancel := context.WithCancel(ctx(t))
	err := h.agent.Turn(c, h.ref, app.Prompt{Text: "hang"}, &recorder{h: h, live: func(app.Live) { cancel() }})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := h.turn(ctx(t), "after"); err != nil {
		t.Fatalf("process unusable after interrupt: %v", err)
	}
}

func TestToolRequestAsksUser(t *testing.T) {
	h := newHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	got, err := h.turn(ctx(t), "tool")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.HasSuffix(got[0], `=call:toolu_1:Bash:TOOL_KIND_EXECUTE:ls:{"command":"ls"}`) ||
		!strings.HasSuffix(got[1], "=result:toolu_1:false:file.txt") {
		t.Fatalf("live %q", got)
	}
	p := h.asked[0].GetPermission()
	if len(h.asked) != 1 || h.asked[0].GetCall() != "toolu_1" || p.GetTool() != "Bash" || p.GetTitle() != "ls" || p.GetInput() != `{"command":"ls"}` || len(p.GetOptions()) != 3 {
		t.Fatalf("asked %v", h.asked)
	}
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionDeny, Message: "not that"} }
	if _, err := h.turn(ctx(t), "tool"); err != nil {
		t.Fatal(err)
	}
	log := h.logLines()
	allow, deny := log[len(log)-2], log[len(log)-1]
	if allow != `answer {"behavior":"allow","updatedInput":{"command":"ls"}}` {
		t.Fatalf("allow sent %q", allow)
	}
	if deny != `answer {"behavior":"deny","message":"not that"}` {
		t.Fatalf("deny sent %q", deny)
	}
}

func (h *harness) lastAnswer() string {
	log := h.logLines()
	return log[len(log)-1]
}

func TestSessionFollowsClaudeCodeToANewSession(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "bad-move"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 1 {
		t.Fatalf("bound %q after a move to an invalid id", h.bound)
	}
	h.ref.Native = h.bound[0]
	if _, err := h.turn(ctx(t), "move"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 2 || h.bound[1] != "0ea84ff5-bb1c-4c32-804b-7c71473ec452" {
		t.Fatalf("bound %q", h.bound)
	}
}

func TestFramesThatShowNothingAreSignsOfLife(t *testing.T) {
	h := newHarness(t)
	got, err := h.turn(ctx(t), "quiet")
	if err != nil {
		t.Fatal(err)
	}
	if n := h.alive.Load(); n < 4 || len(got) != 0 {
		t.Fatalf("%d signs of life, live %q", n, got)
	}
}

func TestQuestionsAskUser(t *testing.T) {
	h := newHarness(t)
	h.answer = func(*apppb.Request) app.Answer {
		return app.Answer{Answers: []*apppb.QuestionAnswer{
			{QuestionId: "0", Choices: []string{"Postgres"}}, {QuestionId: "1", Choices: []string{"Docs", "Tests"}},
		}}
	}
	if _, err := h.turn(ctx(t), "question"); err != nil {
		t.Fatal(err)
	}
	q := h.asked[0].GetQuestions().GetQuestions()
	if len(q) != 2 || q[0].GetId() != "0" || q[0].GetHeader() != "DB" || q[0].GetChoices()[0].GetDescription() != "One file" ||
		q[0].GetMultiple() || !q[1].GetMultiple() || !q[0].GetOther() {
		t.Fatalf("asked %v", h.asked)
	}
	got := h.lastAnswer()
	if !strings.HasPrefix(got, `answer {"behavior":"allow","updatedInput":{"answers":{"Which database?":"Postgres","Which extras?":"Docs, Tests"},"questions":[`) {
		t.Fatalf("sent %q", got)
	}
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{} }
	if _, err := h.turn(ctx(t), "question"); err != nil {
		t.Fatal(err)
	}
	if got := h.lastAnswer(); got != `answer {"behavior":"deny","message":"The user declined to answer."}` {
		t.Fatalf("declined sent %q", got)
	}
	asked := len(h.asked)
	if _, err := h.turn(ctx(t), "bad-question"); err != nil {
		t.Fatal(err)
	}
	if got := h.lastAnswer(); len(h.asked) != asked || !strings.Contains(got, `"behavior":"deny"`) {
		t.Fatalf("questions it cannot show: asked %d, sent %q", len(h.asked)-asked, got)
	}
}

func TestDenyAndStopEndsTheTurn(t *testing.T) {
	h := newHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionStop} }
	if _, err := h.turn(ctx(t), "stop"); !errors.Is(err, app.ErrTurnStopped) {
		t.Fatalf("expected a user stop, got %v", err)
	}
	p := h.asked[0].GetPermission()
	if p.GetDetail() != "rm deletes files" || p.GetOptions()[2].GetKind() != apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP {
		t.Fatalf("asked %v", p)
	}
	if got := h.lastAnswer(); got != `answer {"behavior":"deny","interrupt":true,"message":"The user denied this tool use."}` {
		t.Fatalf("sent %s", got)
	}
	// Denied without stopping, the same end is a failure.
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionDeny} }
	if _, err := h.turn(ctx(t), "stop"); err == nil {
		t.Fatal("no error")
	}
}

func TestPlanAskedForApproval(t *testing.T) {
	h := newHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllowEdits} }
	if _, err := h.turn(ctx(t), "plan"); err != nil {
		t.Fatal(err)
	}
	p := h.asked[0].GetPermission()
	var ids []string
	for _, o := range p.GetOptions() {
		ids = append(ids, o.GetId())
	}
	if p.GetTool() != "ExitPlanMode" || p.GetDetail() != "# Plan\n\nDo it." || !slices.Equal(ids, []string{"allow", "allow-edits", "deny", "stop"}) {
		t.Fatalf("asked %v", p)
	}
	want := `answer {"behavior":"allow","updatedInput":{"plan":"# Plan\n\nDo it.","planFilePath":"/p/plan.md"},` +
		`"updatedPermissions":[{"destination":"session","mode":"acceptEdits","type":"setMode"}]}`
	if got := h.lastAnswer(); got != want {
		t.Fatalf("sent %s", got)
	}
}

func TestRequestCancelledByClaudeIsWithdrawn(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cancel-ask"); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 {
		t.Fatalf("asked %d times", len(h.asked))
	}
	for _, l := range h.logLines() {
		if strings.HasPrefix(l, "answer") || strings.HasPrefix(l, "unexpected") {
			t.Fatalf("answered a cancelled request: %q", l)
		}
	}
}

func TestFailedAndAbandonedTurns(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "fail"); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("fail: %v", err)
	}
	for prompt, want := range map[string]string{
		"fail-run": "API Error: 529 overloaded; retries exhausted",
		"fail-odd": "shape we do not know",
	} {
		if _, err := h.turn(ctx(t), prompt); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", prompt, err)
		}
	}
	// Why it exited is on stderr, after much else.
	_, err := h.turn(ctx(t), "die")
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.HasSuffix(err.Error(), "Error: session store is corrupt") {
		t.Fatalf("die: %v", err)
	}
	if len(err.Error()) > 2*maxError {
		t.Fatalf("die: unbounded error of %d bytes", len(err.Error()))
	}
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatalf("no restart after exit: %v", err)
	}
}

// A Claude Code that takes no input cannot hold a turn forever: the write
// gives up, and the process is replaced on the next turn.
func TestWedgedInputFailsTurn(t *testing.T) {
	timeout := writeTimeout
	writeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { writeTimeout = timeout })
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "deaf"); err != nil {
		t.Fatal(err)
	}
	// Larger than a pipe holds.
	errc := make(chan error, 1)
	go func() { _, err := h.turn(ctx(t), strings.Repeat("x", 1<<20)); errc <- err }()
	select {
	case err := <-errc:
		if err == nil || !strings.Contains(err.Error(), "write") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn stuck writing to Claude Code")
	}
	h.gone(h.child())
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatalf("no restart after a wedged process: %v", err)
	}
}

// Closing Claude Code ends what it left running.
func TestCloseEndsWhatClaudeStarted(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "leave-child"); err != nil {
		t.Fatal(err)
	}
	child := h.child()
	h.agent.Close()
	h.gone(child)
}

// child is the pid of the command the fake started.
func (h *harness) child() int {
	for _, l := range h.logLines() {
		if v, ok := strings.CutPrefix(l, "child "); ok {
			pid, _ := strconv.Atoi(v)
			return pid
		}
	}
	h.t.Fatal("no child started")
	return 0
}

// A Node started from a Claude Code session does not make its sessions part
// of that one; the user's own settings still apply.
func TestParentClaudeCodeIsNotInherited(t *testing.T) {
	h := newHarness(t)
	t.Setenv("ANTHROPIC_BASE_URL", "")
	for k, v := range map[string]string{
		"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "parent", "CLAUDE_CODE_MESSAGING_SOCKET": "/tmp/parent.sock",
		"CLAUDE_CODE_USE_BEDROCK": "1",
	} {
		t.Setenv(k, v)
	}
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, l := range h.logLines() {
		if strings.HasPrefix(l, "env ") {
			env = append(env, l)
		}
	}
	if len(env) != 0 {
		t.Fatalf("Claude Code got %q", env)
	}
}

func TestMissingCommandFailsTurn(t *testing.T) {
	h := newHarness(t)
	h.agent.Command = filepath.Join(t.TempDir(), "no-such-claude")
	if _, err := h.turn(ctx(t), "x"); err == nil {
		t.Fatal("no error")
	}
}

func (r *recorder) Limits(w []*apppb.LimitWindow) error {
	r.h.outputMu.Lock()
	defer r.h.outputMu.Unlock()
	r.h.limits = append(r.h.limits, w)
	return nil
}

func TestChildEnvReuse(t *testing.T) {
	h := newHarness(t)
	for _, value := range []string{"first", "first", "second"} {
		t.Setenv("HTTPS_PROXY", "http://"+value+".invalid")
		if _, err := h.turn(ctx(t), "hi"); err != nil {
			t.Fatal(err)
		}
	}
	if h.launches() != 2 {
		t.Fatal("expected one restart after environment change")
	}
}

func TestChildEnvReuseAfterTokenRotation(t *testing.T) {
	h := newHarness(t)
	h.ref.Provider = secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic-first")
	if _, err := h.turn(ctx(t), "first"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.ref.Provider.SecretFile, []byte("synthetic-second"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn(ctx(t), "second"); err != nil {
		t.Fatal(err)
	}
	if h.launches() != 2 {
		t.Fatal("reused a process with the previous account token")
	}
}
