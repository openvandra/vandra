package fakeagent

import (
	"context"
	"fmt"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// AskPrefix starts a prompt that makes the agent ask before it runs the
// rest of the prompt, as RunPrefix does.
const AskPrefix = "ask "

// QuestionsPrompt makes the agent ask the user questions.
const QuestionsPrompt = "questions"

const (
	allow = "allow"
	deny  = "deny"
)

// asked asks the user what prompt says to and says what came of it, and
// whether the user allowed a command to run.
func (Agent) asked(ctx context.Context, prompt string, out app.Output) (said string, allowed bool, err error) {
	if cmd, ok := strings.CutPrefix(prompt, AskPrefix); ok {
		ans, err := out.Ask(ctx, &apppb.Request{Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool:   "Shell",
			Title:  cmd,
			Input:  fmt.Sprintf(`{"command":%q}`, cmd),
			Detail: "The fake agent wants to run **" + cmd + "**.",
			Options: []*apppb.Option{
				{Id: allow, Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
				{Id: deny, Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			},
		}}})
		if err != nil {
			return "", false, err
		}
		if ans.Option != allow {
			return "Denied.", false, nil
		}
		return "Allowed.", true, nil
	}
	if prompt != QuestionsPrompt {
		return "", false, nil
	}
	ans, err := out.Ask(ctx, &apppb.Request{Kind: &apppb.Request_Questions{Questions: &apppb.Questions{
		Questions: []*apppb.Question{
			{Id: "db", Header: "Database", Text: "Which database?", Other: true, Choices: []*apppb.Choice{
				{Label: "SQLite", Description: "One file"}, {Label: "Postgres", Description: "A server"},
			}},
			{Id: "extras", Header: "Extras", Text: "What else?", Multiple: true, Choices: []*apppb.Choice{
				{Label: "Docs"}, {Label: "Tests"},
			}},
		},
	}}})
	if err != nil {
		return "", false, err
	}
	if len(ans.Answers) == 0 {
		return "Declined.", false, nil
	}
	var answers []string
	for _, a := range ans.Answers {
		answers = append(answers, a.GetQuestionId()+"="+strings.TrimSpace(strings.Join(append(a.GetChoices(), a.GetText()), " ")))
	}
	return "Answered " + strings.Join(answers, ", ") + ".", false, nil
}
