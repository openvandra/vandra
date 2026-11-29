package claude

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// askTool is Claude Code's tool for asking the user questions. It runs
// once allowed with the answers in its input.
const askTool = "AskUserQuestion"

type askInput struct {
	Questions []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Multi    bool   `json:"multiSelect"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

// questions shows AskUserQuestion's input as Questions, each by its index.
// Claude Code always lets the user type an answer of their own.
func questions(input json.RawMessage) (*apppb.Request, bool) {
	var in askInput
	if len(input) > maxInput || json.Unmarshal(input, &in) != nil || len(in.Questions) == 0 {
		return nil, false
	}
	qs := &apppb.Questions{}
	for i, q := range in.Questions {
		pq := &apppb.Question{Id: strconv.Itoa(i), Header: truncate(q.Header, maxTitle), Text: q.Question, Multiple: q.Multi, Other: true}
		for _, o := range q.Options {
			pq.Choices = append(pq.Choices, &apppb.Choice{Label: o.Label, Description: o.Description})
		}
		qs.Questions = append(qs.Questions, pq)
	}
	return &apppb.Request{Kind: &apppb.Request_Questions{Questions: qs}}, true
}

// answered is AskUserQuestion's input with the user's answers: by question
// text, several choices joined by ", " as Claude Code does.
func answered(input json.RawMessage, answers []*apppb.QuestionAnswer) (json.RawMessage, error) {
	var in askInput
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(input, &fields); err != nil {
		return nil, err
	}
	byText := map[string]string{}
	for _, a := range answers {
		i, _ := strconv.Atoi(a.GetQuestionId())
		text := a.GetText()
		if text == "" {
			text = strings.Join(a.GetChoices(), ", ")
		}
		byText[in.Questions[i].Question] = text
	}
	b, err := json.Marshal(byText)
	if err != nil {
		return nil, err
	}
	fields["answers"] = b
	return json.Marshal(fields)
}

// answerQuestions answers AskUserQuestion: allowed with the answers, or
// denied if the user declined them.
func (t *turn) answerQuestions(id string, input json.RawMessage, ans app.Answer) error {
	if len(ans.Answers) == 0 {
		msg := ans.Message
		if msg == "" {
			msg = "The user declined to answer."
		}
		return t.p.respond(id, map[string]any{"behavior": "deny", "message": msg})
	}
	in, err := answered(input, ans.Answers)
	if err != nil {
		return err
	}
	return t.p.respond(id, map[string]any{"behavior": "allow", "updatedInput": in})
}
