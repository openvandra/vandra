package fakeagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// transcript projects every line of session's transcript.
var session = app.SessionRef{ID: "s"}

// liveFunc is an Output taking live items; the fake agent asks nothing.
type liveFunc func(app.Live) error

func (f liveFunc) Live(l app.Live) error { return f(l) }

func (liveFunc) Bind(string) error { return nil }

func (liveFunc) Submitted() {}

func (liveFunc) Applied() error { return nil }

func (liveFunc) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error { return nil }

func (liveFunc) Commands([]*apppb.Command) error { return nil }

func (liveFunc) Moved(string) error { return nil }

func (liveFunc) Alive() {}

func (liveFunc) Call(context.Context, string, json.RawMessage) (string, error) {
	return "", errors.New("no tools")
}

func (liveFunc) Ask(context.Context, *apppb.Request) (app.Answer, error) {
	panic("fake agent asked")
}

func transcript(t *testing.T, a Agent) []string { return transcriptOf(t, a, session) }

func transcriptOf(t *testing.T, a Agent, session app.SessionRef) []string {
	t.Helper()
	f, err := os.Open(a.TranscriptPath(session))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		items, err := a.Project(sc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			switch k := it.GetKind().(type) {
			case *apppb.Item_User:
				out = append(out, "user:"+k.User.GetText())
			case *apppb.Item_Agent:
				out = append(out, "agent:"+k.Agent.GetText())
			case *apppb.Item_Plan:
				out = append(out, "plan")
			case *apppb.Item_Interruption:
				out = append(out, "interruption")
			case *apppb.Item_Compaction:
				out = append(out, "compaction:"+k.Compaction.GetSummary())
			case *apppb.Item_ToolCall:
				out = append(out, "call:"+k.ToolCall.GetCallId()+":"+k.ToolCall.GetTitle())
			case *apppb.Item_ToolResult:
				r := "result:" + k.ToolResult.GetCallId() + ":" + k.ToolResult.GetOutput()
				for _, im := range k.ToolResult.GetImages() {
					c, _, err := image.DecodeConfig(bytes.NewReader(im.GetData()))
					if err != nil {
						t.Fatal(err)
					}
					r += fmt.Sprintf("[%dx%d]", c.Width, c.Height)
				}
				out = append(out, r)
			}
		}
	}
	return out
}

func TestStreamsReplyThenWritesTranscript(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	var partials []string
	var ids []string
	err := a.Turn(context.Background(), session, app.Prompt{Text: "hi  there"}, liveFunc(func(l app.Live) error {
		partials = append(partials, l.Item.GetAgent().GetText())
		ids = append(ids, l.Item.GetId())
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(partials, "|") != "You|You said:|You said: hi|You said: hi there" {
		t.Fatalf("partials %q", partials)
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("partials of one reply changed id: %q", ids)
		}
	}
	if got := strings.Join(transcript(t, a), "|"); got != "user:hi  there|agent:You said: hi there" {
		t.Fatalf("transcript %q", got)
	}
}

func TestRunUsesAToolBeforeReplying(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	var kinds []string
	err := a.Turn(context.Background(), session, app.Prompt{Text: RunPrefix + "ls"}, liveFunc(func(l app.Live) error {
		kinds = append(kinds, fmt.Sprintf("%T", l.Item.GetKind()))
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if kinds[0] != "*apppb.Item_ToolCall" || kinds[1] != "*apppb.Item_ToolResult" {
		t.Fatalf("live %q", kinds)
	}
	tr := transcript(t, a)
	call, _ := strings.CutPrefix(tr[1], "call:")
	id, title, _ := strings.Cut(call, ":")
	if len(tr) != 4 || id == "" || title != "ls" || tr[2] != "result:"+id+":ran: ls" || tr[3] != "agent:You said: run ls" {
		t.Fatalf("transcript %q", tr)
	}
}

func TestStepsRunsEachCommandInTurn(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: StepsPrefix + "ls; ; cat a.go"}, liveFunc(func(app.Live) error { return nil })); err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, l := range transcript(t, a) {
		if _, r, ok := strings.Cut(l, ":ran: "); ok {
			ran = append(ran, r)
		}
	}
	if strings.Join(ran, "|") != "ls|cat a.go" {
		t.Fatalf("ran %q", ran)
	}
	if n := len(stepped(StepsPrefix + strings.Repeat("ls;", 99))); n != maxSteps {
		t.Errorf("99 commands run %d", n)
	}
}

func TestShotTakesScreenshots(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: ShotPrefix + " 2"}, liveFunc(func(app.Live) error { return nil })); err != nil {
		t.Fatal(err)
	}
	tr := transcript(t, a)
	if len(tr) != 4 || !strings.HasSuffix(tr[2], ":2 screenshot(s)[640x400][720x440]") {
		t.Fatalf("transcript %q", tr)
	}
	for _, p := range []string{"shot 0", "shot x", "shots"} {
		if _, ok := shots(p); ok {
			t.Errorf("%q takes screenshots", p)
		}
	}
	if n, _ := shots("shot big"); n != -1 {
		t.Errorf("shot big takes %d", n)
	}
	if n, _ := shots("shot 99"); n != maxShots {
		t.Errorf("shot 99 takes %d", n)
	}
}

func TestCancelledTurnIsWrittenAsInterrupted(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	err := a.Turn(ctx, session, app.Prompt{Text: "a b c"}, liveFunc(func(app.Live) error {
		cancel()
		return nil
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(transcript(t, a), "|"); got != "user:a b c|interruption" {
		t.Fatalf("transcript %q", got)
	}
}

func TestFailPrompt(t *testing.T) {
	if err := (Agent{Dir: t.TempDir()}).Turn(context.Background(), session, app.Prompt{Text: FailPrompt}, nil); err == nil {
		t.Fatal("no error")
	}
}

func TestProjectRejectsUnknownLines(t *testing.T) {
	for _, l := range []string{`not json`, `{"id":"x","role":"robot","text":""}`} {
		if _, err := (Agent{}).Project([]byte(l)); err == nil {
			t.Errorf("%s: no error", l)
		}
	}
}

func TestRepliesPretendToUseTokens(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	s := app.SessionRef{ID: "s", Cwd: "/p"}
	if err := a.Turn(context.Background(), s, app.Prompt{Text: "two words"}, liveFunc(func(app.Live) error { return nil })); err != nil {
		t.Fatal(err)
	}
	files, err := a.Ledger(context.Background())
	if err != nil || len(files) != 1 || files[0].Native != "s" || !files[0].Main {
		t.Fatalf("ledger %v, %v", files, err)
	}
	b, err := os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	var got []app.Usage
	m := a.Meter()
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		got = append(got, m.Line([]byte(l))...)
	}
	if len(got) != 1 || got[0].Cwd != "/p" || got[0].Tokens.Input != 20 || got[0].Tokens.Output != 4 || got[0].Model != Model {
		t.Fatalf("usage %+v", got)
	}

	// A model chosen is the one it pretends to have asked.
	s.Model = "claude-haiku-5-5"
	if err := a.Turn(context.Background(), s, app.Prompt{Text: "again"}, liveFunc(func(app.Live) error { return nil })); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(files[0].Path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if u := m.Line([]byte(lines[len(lines)-1])); len(u) != 1 || u[0].Model != s.Model {
		t.Fatalf("usage %+v", u)
	}
}

func TestDelegateHandsTheTaskToASubagent(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: DelegatePrefix + "the roots"}, liveFunc(func(app.Live) error { return nil })); err != nil {
		t.Fatal(err)
	}
	call, _ := strings.CutPrefix(transcript(t, a)[1], "call:")
	id, title, _ := strings.Cut(call, ":")
	if title != "the roots" {
		t.Fatalf("call %q", call)
	}
	items, ok, err := a.Subagent(context.Background(), session, id)
	if err != nil || !ok || len(items) != 4 || items[0].GetUser().GetText() != "the roots" {
		t.Fatalf("subagent %v, %v, %v", items, ok, err)
	}
	if _, ok, _ := a.Subagent(context.Background(), session, "nope"); ok {
		t.Fatal("found a subagent no call started")
	}
}

func TestPlanStartsThenAdvances(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	var live []string
	err := a.Turn(context.Background(), session, app.Prompt{Text: PlanPrefix + "test, fix, ship"}, liveFunc(func(l app.Live) error {
		if p := l.Item.GetPlan(); p != nil {
			var steps []string
			for _, s := range p.GetSteps() {
				steps = append(steps, s.GetText()+"="+s.GetStatus().String())
			}
			live = append(live, strings.Join(steps, ","))
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"test=PLAN_STATUS_IN_PROGRESS,fix=PLAN_STATUS_PENDING,ship=PLAN_STATUS_PENDING",
		"test=PLAN_STATUS_COMPLETED,fix=PLAN_STATUS_IN_PROGRESS,ship=PLAN_STATUS_PENDING",
	}
	if !slices.Equal(live, want) {
		t.Fatalf("plans %q", live)
	}
	if tr := transcript(t, a); len(tr) != 4 {
		t.Fatalf("transcript %q", tr)
	}
}

func TestForkKeepsTheTranscriptThroughAnItem(t *testing.T) {
	b := []byte(`{"id":"u1","role":"user"}` + "\n" + `{"id":"a1","role":"agent"}` + "\n" + `{"id":"u2","role":"user"}` + "\n")
	kept, err := through(b, "a1")
	if err != nil || string(kept) != `{"id":"u1","role":"user"}`+"\n"+`{"id":"a1","role":"agent"}`+"\n" {
		t.Fatalf("kept %q, %v", kept, err)
	}
	if _, err := through(b, "gone"); err == nil {
		t.Fatal("forked at an item that is not there")
	}
}

func (r liveFunc) Limits(w []*apppb.LimitWindow) error { return nil }
