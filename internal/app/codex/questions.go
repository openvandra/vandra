package codex

import (
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

type inputParams struct {
	TurnID    string `json:"turnId"`
	Questions []struct {
		ID       string `json:"id"`
		Header   string `json:"header"`
		Question string `json:"question"`
		IsOther  bool   `json:"isOther"`
		IsSecret bool   `json:"isSecret"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

// questions shows request_user_input's questions as Questions. A question
// without options takes a typed answer. Secret answers are not asked for:
// a request's answer is kept and shown to every client until Codex has it.
func questions(raw json.RawMessage, turn string) (*apppb.Request, bool) {
	var p inputParams
	if json.Unmarshal(raw, &p) != nil || p.TurnID != turn || len(p.Questions) == 0 {
		return nil, false
	}
	qs := &apppb.Questions{}
	for _, q := range p.Questions {
		if q.IsSecret || q.ID == "" {
			return nil, false
		}
		pq := &apppb.Question{Id: q.ID, Header: truncate(q.Header, maxTitle), Text: q.Question, Other: q.IsOther || len(q.Options) == 0}
		for _, o := range q.Options {
			pq.Choices = append(pq.Choices, &apppb.Choice{Label: o.Label, Description: o.Description})
		}
		qs.Questions = append(qs.Questions, pq)
	}
	return &apppb.Request{Kind: &apppb.Request_Questions{Questions: qs}}, true
}

// inputAnswers is request_user_input's response: each question's picked
// labels, or its typed answer. No answers declines the questions.
func inputAnswers(ans app.Answer) map[string]any {
	byID := map[string]any{}
	for _, a := range ans.Answers {
		picked := a.GetChoices()
		if a.GetText() != "" {
			picked = []string{a.GetText()}
		}
		byID[a.GetQuestionId()] = map[string]any{"answers": picked}
	}
	return map[string]any{"answers": byID}
}
