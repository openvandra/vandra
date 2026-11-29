package fakeagent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// answering is an Output that answers every request with answer.
type answering struct {
	liveFunc
	answer app.Answer
	asked  []*apppb.Request
}

func (o *answering) Ask(_ context.Context, r *apppb.Request) (app.Answer, error) {
	o.asked = append(o.asked, r)
	return o.answer, nil
}

func ran(lines []string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "call:") })
}

func TestAskRunsOnlyWhatIsAllowed(t *testing.T) {
	for option, want := range map[string]bool{allow: true, deny: false} {
		a := Agent{Dir: t.TempDir()}
		out := &answering{liveFunc: func(app.Live) error { return nil }, answer: app.Answer{Option: option}}
		if err := a.Turn(context.Background(), session, app.Prompt{Text: "ask ls"}, out); err != nil {
			t.Fatal(err)
		}
		if len(out.asked) != 1 || out.asked[0].GetPermission().GetTitle() != "ls" {
			t.Fatalf("asked %v", out.asked)
		}
		if got := transcript(t, a); ran(got) != want {
			t.Errorf("%s: ran = %v: %q", option, !want, got)
		}
	}
}

func TestQuestionsSayWhatWasAnswered(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	out := &answering{liveFunc: func(app.Live) error { return nil }, answer: app.Answer{Answers: []*apppb.QuestionAnswer{
		{QuestionId: "db", Text: "MySQL"}, {QuestionId: "extras", Choices: []string{"Docs", "Tests"}},
	}}}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: QuestionsPrompt}, out); err != nil {
		t.Fatal(err)
	}
	got := transcript(t, a)
	if want := "agent:You said: questions Answered db=MySQL, extras=Docs Tests."; got[len(got)-1] != want {
		t.Errorf("got %q, want %q", got[len(got)-1], want)
	}
}
