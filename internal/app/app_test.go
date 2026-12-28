package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const sid = "sessionaaaaaaaaaaaaaaaaaaa"

// gate is an agent whose turns write the prompt to the transcript, stream
// "hi", and then wait to be released; a released turn writes its reply. With
// land set, it streams "hi" under a temporary id, finishes it under its
// transcript id, and streams a second reply "more". With bind set, it names
// a session the way an agent choosing its own ids would, binding "n1" on the
// first turn and keeping the transcript under that name. Its transcript
// lines are "role\tid\ttext".
type gate struct {
	dir     string
	land    bool
	bind    bool
	natives []string // SessionRef.Native seen by each turn
	levels  []string // SessionRef.Permission seen by each turn
	models  []string // SessionRef.Model and Effort seen by each turn
	forks   []string // SessionRef.ForkFrom and ForkAt seen by each turn
	// providers is each turn's provider, as "id:secret", or "" for none.
	providers []string
	// keyFiles is the key file each turn's provider was given, if any.
	keyFiles []string
	files    []File
	started  chan string
	// pictures are the images the "picture" prompt shows.
	pictures [][]byte

	mu         sync.Mutex
	past       []Past
	historyErr error
	release    chan error
	replies    atomic.Int64
	// steered takes what a turn is steered with; refuseSteers has it take
	// none.
	steered      chan string
	refuseSteers atomic.Bool
}

func (g *gate) Transcript(s SessionRef) Transcript { return Transcript{Path: g.TranscriptPath(s)} }

func (g *gate) Forks() {}

func (g *gate) PrepareRewind(SessionRef) error { return nil }

var gateLevels = []*apppb.PermissionLevel{
	{Id: "ask", Label: "Ask", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK},
	{Id: "full", Label: "Full", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
}

func (g *gate) Permissions() []*apppb.PermissionLevel { return gateLevels }

// TranscriptPath names a bound session's file after its native id, and an
// unbound one's after its Vandra id, anew each time it was taken back.
func (g *gate) TranscriptPath(s SessionRef) string {
	if s.Native != "" {
		return filepath.Join(g.dir, "native-"+s.Native)
	}
	if s.Rewinds > 0 {
		return filepath.Join(g.dir, fmt.Sprintf("%s-%d", s.ID, s.Rewinds))
	}
	return filepath.Join(g.dir, s.ID)
}

func (g *gate) History(context.Context, int) ([]Past, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.past, g.historyErr
}

func (g *gate) setHistory(past []Past, err error) {
	g.mu.Lock()
	g.past, g.historyErr = past, err
	g.mu.Unlock()
}

func (g *gate) write(s SessionRef, role, id, text string) error {
	f, err := os.OpenFile(g.TranscriptPath(s), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\n", role, id, text)
	return err
}

func (g *gate) Turn(ctx context.Context, session SessionRef, p Prompt, out Output) error {
	out.Submitted()
	prompt := p.Told(nil)
	g.files = append(g.files, p.Files...)
	emit := out.Live
	n := g.replies.Add(1)
	g.natives = append(g.natives, session.Native)
	g.levels = append(g.levels, session.Permission)
	g.models = append(g.models, session.Model+"/"+session.Effort)
	g.forks = append(g.forks, session.ForkFrom+"@"+session.ForkAt)
	g.providers = append(g.providers, seenProvider(session.Provider))
	if session.Provider != nil {
		g.keyFiles = append(g.keyFiles, session.Provider.SecretFile)
	}
	if err := out.Applied(); err != nil {
		return err
	}
	if prompt == "move" {
		if err := out.Moved("full"); err != nil {
			return err
		}
	}
	if session.Native == "" && session.ForkFrom != "" {
		// Copies the original under the native id "copy".
		b, err := os.ReadFile(filepath.Join(g.dir, "native-"+session.ForkFrom))
		if err != nil {
			return err
		}
		if err := out.Bind("copy"); err != nil {
			return err
		}
		session.Native = "copy"
		if err := os.WriteFile(g.TranscriptPath(session), b, 0o600); err != nil {
			return err
		}
	}
	if prompt == "rebind" {
		// Moves on to a session of its own, as Claude Code does on /clear.
		if err := out.Bind("n2"); err != nil {
			return err
		}
		session.Native = "n2"
	}
	if g.bind && session.Native == "" {
		if err := out.Bind("n1"); err != nil {
			return err
		}
		session.Native = "n1"
	}
	if err := g.write(session, "user", fmt.Sprint("u", n), prompt); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case g.started <- prompt:
	}
	if prompt == "signed-out" {
		return fmt.Errorf("gate: not signed in: %w", ErrSignedOut)
	}
	if prompt == "picture" {
		return g.picture(ctx, session, n, emit)
	}
	if prompt == "ask first" {
		// Asks before it shows anything live.
		ans, err := out.Ask(ctx, permission("ls"))
		if err != nil {
			return err
		}
		return g.write(session, "agent", fmt.Sprint("r", n), "answer:"+ans.Option)
	}
	if prompt == "retry" {
		// Retries its model, then says the retry is over.
		retry := &apppb.Item{Id: "retry", Kind: &apppb.Item_Retry{Retry: &apppb.AgentRetry{Attempt: 1}}}
		if err := emit(Live{Item: retry}); err != nil {
			return err
		}
		if err := emit(Live{Replaces: retry.GetId()}); err != nil {
			return err
		}
	}
	reply := &apppb.Item{Id: fmt.Sprint("r", n), Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "hi"}}}
	if g.land {
		partial := &apppb.Item{Id: fmt.Sprint("p", n), Kind: reply.GetKind()}
		if err := emit(Live{Item: partial}); err != nil {
			return err
		}
		if err := g.write(session, "agent", reply.GetId(), "hi"); err != nil {
			return err
		}
		if err := emit(Live{Item: reply, Replaces: partial.GetId()}); err != nil {
			return err
		}
		reply = &apppb.Item{Id: fmt.Sprint("m", n), Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "more"}}}
	}
	if err := emit(Live{Item: reply}); err != nil {
		return err
	}
	if prompt == "question" {
		ans, err := out.Ask(ctx, questions())
		if err != nil {
			return err
		}
		var got []string
		for _, a := range ans.Answers {
			got = append(got, a.GetQuestionId()+"="+strings.Join(a.GetChoices(), "+")+a.GetText())
		}
		return g.write(session, "agent", reply.GetId(), "answers:"+strings.Join(got, ",")+":"+ans.Message)
	}
	if strings.HasPrefix(prompt, "ask") {
		ans, err := out.Ask(ctx, permission("ls"))
		if err != nil {
			return err
		}
		if prompt != "ask then wait" {
			return g.write(session, "agent", reply.GetId(), "answer:"+ans.Option+":"+ans.Message)
		}
	}
	if prompt == "wake up" {
		// Silent until released once, then shows a sign of life.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-g.release:
			if err != nil {
				return err
			}
		}
		out.Alive()
	}
	if prompt == "beat" {
		// Shows signs of life for a while, then finishes.
		for range 30 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
			out.Alive()
		}
		return g.write(session, "agent", reply.GetId(), "done")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.release:
		if err != nil {
			return err
		}
		return g.write(session, "agent", reply.GetId(), reply.GetAgent().GetText())
	}
}

// questions asks for one pick or a typed answer, and for any of two picks.
func questions() *apppb.Request {
	return &apppb.Request{Kind: &apppb.Request_Questions{Questions: &apppb.Questions{Questions: []*apppb.Question{
		{Id: "db", Text: "Which database?", Choices: []*apppb.Choice{{Label: "SQLite"}, {Label: "Postgres"}}, Other: true},
		{Id: "extras", Text: "Which extras?", Choices: []*apppb.Choice{{Label: "Docs"}, {Label: "Tests"}}, Multiple: true},
	}}}}
}

func permission(command string) *apppb.Request {
	return &apppb.Request{Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
		Tool: "Bash", Title: command, Input: `{"command":"` + command + `"}`,
		Options: []*apppb.Option{
			{Id: "allow", Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
			{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
		},
	}}}
}

func (g *gate) Project(line []byte) ([]*apppb.Item, error) {
	f := strings.SplitN(string(line), "\t", 3)
	if len(f) != 3 {
		return nil, errors.New("bad line")
	}
	it := &apppb.Item{Id: f[1]}
	switch f[0] {
	case "user":
		it.Kind = &apppb.Item_User{User: &apppb.UserMessage{Text: f[2]}}
	case "agent":
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: f[2]}}
	case "link":
		it.Kind = &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{CallId: f[1], Tool: "mcp__vandra__request_link", Input: f[2]}}
	case "result":
		r := &apppb.ToolResult{CallId: "c"}
		for _, b64 := range strings.Split(f[2], ",") {
			b, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, err
			}
			r.Images = append(r.Images, &apppb.Image{Data: b})
		}
		it.Kind = &apppb.Item_ToolResult{ToolResult: r}
	default:
		return nil, errors.New("bad role")
	}
	return []*apppb.Item{it}, nil
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store *state.MemStore
	srv   *state.State
	app   *App
	agent *gate
	// stop stops Run and waits for it; stopWith stops it with a cause.
	stop     func()
	stopWith func(cause error)
	offered  Offered
}

func newFixture(t *testing.T) *fixture {
	return newFixtureWith(t, func(g *gate) Agent { return g })
}

// newScratchFixture is a fixture whose Node keeps sessions in no project
// under scratch.
func newScratchFixture(t *testing.T, scratch string) *fixture {
	return newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Scratch = scratch })
}

// newFixtureWith runs the gate as the agent wrap makes of it; setup, if
// any, prepares the app before it runs.
// fixtureLife is how long a fixture's app runs.

// testQueueRoom is the queue fixtures keep, smaller than any host's to
// fill quickly.
var testQueueRoom = queueRoom{entries: 16, bytes: 256 << 10}

var fixtureLife = 5 * time.Second

// startsBrowsers gives the fixtures of a test that starts browsers longer
// to run: a browser starts twice, slowly with the race detector and
// other packages' tests alongside.
func startsBrowsers(t *testing.T) { startsProcesses(t) }

// startsProcesses gives the fixtures of a test that starts real processes
// longer to run: under a full run they start slowly.
func startsProcesses(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })
}

func newFixtureWith(t *testing.T, wrap func(*gate) Agent, setup ...func(*App)) *fixture {
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLife)
	t.Cleanup(cancel)
	store := memStore()
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1), steered: make(chan string, 4)}
	offered := Offered{ID: "gate", Name: "Gate", Agent: wrap(g)}
	a := New(offered)
	a.queueLimit = testQueueRoom
	srv := openState(a, store)
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g, offered: offered}
	for _, prepare := range setup {
		prepare(f.app)
	}
	f.start()
	// Sessions agents start, start without asking: the tests of asking
	// turn it back on.
	f.must("node.setStart", &apppb.StartSettings{Auto: true})
	return f
}

func (f *fixture) start() {
	ctx, stop := context.WithCancelCause(f.ctx)
	done := make(chan error, 1)
	app := f.app
	go func() { done <- app.Run(ctx) }()
	var once sync.Once
	f.stopWith = func(cause error) {
		once.Do(func() {
			stop(cause)
			if err := <-done; !errors.Is(err, context.Canceled) {
				f.t.Errorf("app stopped with %v", err)
			}
		})
	}
	f.stop = func() { f.stopWith(nil) }
	stopThis := f.stop
	f.t.Cleanup(stopThis)
}

func (f *fixture) do(name string, m proto.Message) error {
	payload, err := proto.Marshal(m)
	if err != nil {
		f.t.Fatal(err)
	}
	if name == "router.save" {
		_, err := f.app.saveRouter(f.ctx, keywire.Peer{Role: keywire.RoleMember}, payload)
		return err
	}
	switch name {
	case skillSaveCommand:
		_, err := skillSaver{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, payload)
		return err
	case skillAdoptCommand:
		_, err := skillAdopter{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, payload)
		return err
	case skillImportGitCommand:
		_, err := skillGitImporter{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, payload)
		return err
	case skillSyncGitCommand:
		_, err := skillGitSyncer{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, payload)
		return err
	}
	if isArchiveCommand(name) {
		return f.app.archiveCommand(f.ctx, state.UnlockedCall{Name: name, Payload: payload, Peer: keywire.Peer{Role: keywire.RoleMember}})
	}
	if name == "session.update" {
		return f.app.updateCommandUnlocked(f.ctx, state.UnlockedCall{Name: name, Payload: payload, Peer: keywire.Peer{Role: keywire.RoleMember}})
	}
	h := f.app.commands()[name]
	return f.srv.Update(f.ctx, func(tx state.Tx) error {
		return h(f.ctx, state.Call{Payload: payload, Tx: tx, Peer: keywire.Peer{Role: keywire.RoleMember}})
	})
}

func (f *fixture) must(name string, m proto.Message) {
	f.t.Helper()
	if err := f.do(name, m); err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
}

func (f *fixture) reject(code, name string, m proto.Message) {
	f.t.Helper()
	var r *state.Rejection
	if err := f.do(name, m); !errors.As(err, &r) || r.Code != code {
		f.t.Fatalf("%s: got %v, want rejection %s", name, err, code)
	}
}

func (f *fixture) rows(collection string) map[string][]byte {
	f.t.Helper()
	page, err := f.srv.Read(f.ctx, collection, 0, 1000, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	rows := map[string][]byte{}
	for _, e := range page.Rows {
		if !e.Deleted {
			rows[e.ID] = e.Data
		}
	}
	return rows
}

func (f *fixture) session(id string) *apppb.Session {
	f.t.Helper()
	b, ok := f.rows(sessions)[id]
	if !ok {
		return nil
	}
	s := &apppb.Session{}
	if err := proto.Unmarshal(b, s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// queue reads session id's queue, in order.
func (f *fixture) queue(id string) []*apppb.QueuedMessage {
	f.t.Helper()
	var out []*apppb.QueuedMessage
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err == nil {
			out, err = q.entries()
		}
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// starting reads session id's entry about to start, or nil.
func (f *fixture) starting(id string) *apppb.QueuedMessage {
	f.t.Helper()
	var out *apppb.QueuedMessage
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		out = q.starting()
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// startWith saves s running with m as its entry about to start.
func startWith(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage) error {
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	if err := q.add(m, true, false, testQueueRoom); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// items renders session id's transcript log as short strings.
func (f *fixture) items(id string) []string {
	f.t.Helper()
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(id), 0, 1000, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	return render(f.t, page.Entries...)
}

// live renders session id's live items.
func (f *fixture) live(id string) []string {
	f.t.Helper()
	return render(f.t, f.liveEntries(id)...)
}

// liveEntries are the items session id's live log holds, in order.
func (f *fixture) liveEntries(id string) [][]byte {
	ls := f.app.liveLogs
	ls.mu.Lock()
	defer ls.mu.Unlock()
	var out [][]byte
	if l := ls.logs[id]; l != nil {
		for _, o := range l.order {
			b, _ := proto.Marshal(l.items[o])
			out = append(out, b)
		}
	}
	return out
}

func render(t *testing.T, entries ...[]byte) []string {
	t.Helper()
	var out []string
	for _, e := range entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(e, it); err != nil {
			t.Fatal(err)
		}
		switch k := it.GetKind().(type) {
		case *apppb.Item_User:
			out = append(out, "user:"+k.User.GetText())
		case *apppb.Item_Agent:
			out = append(out, "agent:"+k.Agent.GetText())
		case *apppb.Item_ToolResult:
			r := "result:"
			for _, im := range k.ToolResult.GetImages() {
				r += fmt.Sprintf("[%s %dx%d %d %t %d]", im.GetMediaType(), im.GetWidth(), im.GetHeight(), im.GetSize(), im.GetBlob() != "", len(im.GetData()))
			}
			out = append(out, r)
		default:
			out = append(out, "unknown:"+it.GetId())
		}
	}
	return out
}

func (f *fixture) lastTurn(id string) string {
	o := f.session(id).GetLastTurn()
	return o.GetStatus().String() + o.GetError()
}

func (f *fixture) waitIdle(id string) {
	f.t.Helper()
	for f.session(id).GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		if f.ctx.Err() != nil {
			f.t.Fatalf("session stays %v", f.session(id).GetState())
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *fixture) started(want string) {
	f.t.Helper()
	select {
	case got := <-f.agent.started:
		if got != want {
			f.t.Fatalf("agent got %q, want %q", got, want)
		}
	case <-f.ctx.Done():
		f.t.Fatal("turn never started")
	}
}

func equal(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func create(f *fixture) {
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: f.t.TempDir()})
}

func send(text string) *apppb.SendMessage { return &apppb.SendMessage{SessionId: sid, Text: text} }

func TestTurnRunsToCompletion(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING || f.starting(sid).GetText() != "" {
		t.Fatalf("running session = %v", s)
	}
	for len(f.live(sid)) == 0 && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	equal(t, f.live(sid), "agent:hi")
	equal(t, f.items(sid), "user:hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello", "agent:hi")
	equal(t, f.live(sid))
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}

	f.must("session.send", send("next"))
	f.started("next")
}

// An item the agent says is no longer live leaves the live log at once.
func TestAgentDropsALiveItem(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("retry"))
	f.started("retry")
	for !slices.Contains(f.live(sid), "agent:hi") && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	equal(t, f.live(sid), "agent:hi")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFinishedItemLeavesLiveBeforeTurnEnds(t *testing.T) {
	f := newFixture(t)
	f.agent.land = true
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	for !slices.Equal(f.live(sid), []string{"agent:more"}) && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	equal(t, f.items(sid), "user:hello", "agent:hi")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello", "agent:hi", "agent:more")
	equal(t, f.live(sid))
}

func TestCancelRunningTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello")
	equal(t, f.live(sid))
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("last turn %s", got)
	}
	f.reject("not_running", "turn.cancel", &apppb.CancelTurn{SessionId: sid})
}

func TestCancelBeforeDeliveryNeverReachesAgent(t *testing.T) {
	f := newFixture(t)
	f.stop()
	create(f)
	f.must("session.send", send("hello"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" || f.starting(sid).GetText() != "" {
		t.Fatalf("session %v", f.session(sid))
	}
	f.start()
	f.must("session.send", send("next"))
	f.started("next")
	equal(t, f.items(sid), "user:next")
}

func TestFailedTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- errors.New("boom")
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello")
	equal(t, f.live(sid))
	if got := f.lastTurn(sid); got != "TURN_STATUS_FAILEDboom" {
		t.Fatalf("last turn %s", got)
	}
}

func TestStoppingInterruptsTurns(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.stop()
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("state after stop = %v", s.GetState())
	}
	equal(t, f.live(sid))
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

// A turn the Node was running when it last stopped is not replayed.
func TestTurnWithoutAgentIsInterrupted(t *testing.T) {
	f := newFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir()})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return saveSession(tx, &apppb.Session{Id: sid, State: apppb.SessionState_SESSION_STATE_RUNNING})
	}); err != nil {
		t.Fatal(err)
	}
	f.app.touch(sid)
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestInvalidCommandsChangeNothing(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: "ABC", Cwd: dir})
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: dir, Title: string(make([]byte, maxTitle+1))})
	for _, cwd := range []string{"", "rel", dir + "/../" + filepath.Base(dir), filepath.Join(dir, "missing"), file} {
		f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: cwd})
	}
	f.reject("not_found", "session.send", send("hello"))
	create(f)
	f.reject("exists", "session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: dir})
	f.reject("invalid", "session.send", send(""))
	f.reject("invalid", "session.send", send(string(make([]byte, maxPrompt+1))))
	var r *state.Rejection
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		// A string field holding invalid UTF-8.
		return f.app.commands()["session.send"](f.ctx, state.Call{Payload: []byte{0x12, 1, 0xff}, Tx: tx})
	}); !errors.As(err, &r) || r.Code != "invalid" {
		t.Fatalf("malformed payload: %v", err)
	}
	if s := f.session(sid); s.GetTitle() != "t" || s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("session = %v", s)
	}
	equal(t, f.items(sid))
}

func TestSessionsNeedTheirAgent(t *testing.T) {
	f := newFixture(t)
	for f.rows(agents)["gate"] == nil {
		if f.ctx.Err() != nil {
			t.Fatal("agents never published")
		}
		time.Sleep(time.Millisecond)
	}
	a := &apppb.Agent{}
	if err := proto.Unmarshal(f.rows(agents)["gate"], a); err != nil || a.GetName() != "Gate" {
		t.Fatalf("agent row %v, %v", a, err)
	}
	f.reject("unavailable", "session.create", &apppb.CreateSession{Agent: "gone", Id: sid, Cwd: t.TempDir()})
	f.reject("unavailable", "session.create", &apppb.CreateSession{Id: sid, Cwd: t.TempDir()})

	// A session whose agent this Node no longer runs.
	save := func(s *apppb.Session) {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveSession(tx, s) }); err != nil {
			t.Fatal(err)
		}
	}
	save(&apppb.Session{Id: sid, Agent: "gone", State: apppb.SessionState_SESSION_STATE_IDLE})
	f.reject("unavailable", "session.send", send("hello"))
	if got := f.items(sid); len(got) != 0 {
		t.Fatalf("transcript %q", got)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return startWith(tx, &apppb.Session{Id: sid, Agent: "gone"}, &apppb.QueuedMessage{Text: "hello"})
	}); err != nil {
		t.Fatal(err)
	}
	f.app.touch(sid)
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_FAILEDagent gone is not available on this Node" {
		t.Fatalf("last turn %s", got)
	}
	if s := f.session(sid); f.starting(sid).GetText() != "" {
		t.Fatalf("pending kept: %v", s)
	}
}

func TestAgentBindsItsOwnSessionID(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	if got := f.items(sid); len(got) != 0 { // indexes the transcript before it has a name
		t.Fatalf("transcript %q", got)
	}
	for _, p := range []string{"one", "two"} {
		f.must("session.send", send(p))
		f.started(p)
		f.agent.release <- nil
		f.waitIdle(sid)
	}
	if s := f.session(sid); s.GetNative() != "n1" {
		t.Fatalf("session %v", s)
	}
	equal(t, f.agent.natives, "", "n1")
	equal(t, f.items(sid), "user:one", "agent:hi", "user:two", "agent:hi")
}

// titled is the gate as an agent that names its sessions in its
// transcript, on lines of role "title".
type titled struct{ *gate }

func (titled) LineTitle(line []byte) string {
	if f := strings.SplitN(string(line), "\t", 3); len(f) == 3 && f[0] == "title" {
		return f[2]
	}
	return ""
}

// titleTurn runs a turn in which the agent names the session title.
func titleTurn(f *fixture, prompt, title string) {
	f.t.Helper()
	f.must("session.send", send(prompt))
	f.started(prompt)
	if err := f.agent.write(SessionRef{ID: sid}, "title", "t-"+prompt, title); err != nil {
		f.t.Fatal(err)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	for len(f.app.transcripts.titles()) > 0 {
		if f.ctx.Err() != nil {
			f.t.Fatal("the agent's title was never taken")
		}
		time.Sleep(time.Millisecond)
	}
}

// The agent's title replaces the one the session was created with, but
// not one a person gave it.
func TestAgentTitlesOnlyUnnamedSessions(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return titled{g} })
	create(f)
	titleTurn(f, "hello", "Fix login")
	if got := f.session(sid).GetTitle(); got != "Fix login" {
		t.Fatalf("title %q, want the agent's", got)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String("Mine")})
	titleTurn(f, "again", "Other")
	if got := f.session(sid).GetTitle(); got != "Mine" {
		t.Fatalf("title %q, want the person's", got)
	}
}

// A title already waiting to publish cannot win against a rename in flight.
func TestPendingAgentTitleCannotReplaceARename(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return titled{g} })
	create(f)
	titleTurn(f, "hello", "Agent")
	f.stop()
	x := f.app.transcripts.indexes[sid]
	title := "Pending"
	x.title.Store(&title)
	done := make(chan error, 1)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		go func() { done <- f.app.publishTitles(f.ctx) }()
		return f.app.renameSession(tx, sid, "Mine")
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := f.session(sid); s.GetTitle() != "Mine" || !s.GetNamed() {
		t.Fatalf("renamed session %v", s)
	}
}

func TestCopiesKeepAPersonsNameProtected(t *testing.T) {
	for _, title := range []string{"", "Copy"} {
		t.Run(title, func(t *testing.T) {
			f := newFixture(t)
			withPast(f)
			f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String("Mine")})
			f.must("session.create", &apppb.CreateSession{Id: otherSid, Copy: sid, Title: title})
			f.stop()
			x := &index{}
			inherited := "Agent"
			x.title.Store(&inherited)
			f.app.transcripts.indexes[otherSid] = x
			if err := f.app.publishTitles(f.ctx); err != nil {
				t.Fatal(err)
			}
			want := title
			if want == "" {
				want = "Mine"
			}
			if s := f.session(otherSid); s.GetTitle() != want || !s.GetNamed() {
				t.Fatalf("copied session %v", s)
			}
		})
	}
}
