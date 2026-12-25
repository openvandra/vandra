package app

import (
	"slices"

	"github.com/openvandra/vandra/internal/apppb"
)

// maxAnswerText bounds an answer typed to a question.
const maxAnswerText = 4 << 10

// validAnswer checks m against the request it answers: a Permission takes
// one of its options, Questions an answer to each question or none.
func validAnswer(r *apppb.Request, m *apppb.AnswerRequest) error {
	if _, start := r.GetKind().(*apppb.Request_Start); !start && (m.GetStart() != nil || m.GetRemember()) {
		return invalid("only a start is answered with a choice")
	}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Start:
		return validStartAnswer(m)
	case *apppb.Request_Permission:
		if len(m.GetAnswers()) > 0 {
			return invalid("a permission is answered with an option")
		}
		if !slices.ContainsFunc(k.Permission.GetOptions(), func(o *apppb.Option) bool { return o.GetId() == m.GetOptionId() }) {
			return invalid("no such option")
		}
		return nil
	case *apppb.Request_Secret:
		// Its values go by command "request.answerSecret", which alone marks
		// it saved: here it is only declined.
		if m.GetOptionId() != secretDecline || len(m.GetAnswers()) > 0 {
			return invalid("a secret is given by command request.answerSecret; here it is only declined")
		}
		return nil
	case *apppb.Request_Questions:
		if m.GetOptionId() != "" {
			return invalid("questions are answered with answers, not an option")
		}
		return validAnswers(k.Questions.GetQuestions(), m)
	}
	return invalid("the request cannot be answered")
}

func validAnswers(questions []*apppb.Question, m *apppb.AnswerRequest) error {
	answers := m.GetAnswers()
	if len(answers) == 0 {
		return nil // declined
	}
	if m.GetMessage() != "" {
		return invalid("a message goes only with declined questions")
	}
	if len(answers) != len(questions) {
		return invalid("answer every question, or none")
	}
	answered := map[string]bool{}
	for _, a := range answers {
		i := slices.IndexFunc(questions, func(q *apppb.Question) bool { return q.GetId() == a.GetQuestionId() })
		if i < 0 || answered[a.GetQuestionId()] {
			return invalid("no such question, or one answered twice: " + a.GetQuestionId())
		}
		answered[a.GetQuestionId()] = true
		if err := validReply(questions[i], a); err != nil {
			return err
		}
	}
	return nil
}

func validReply(q *apppb.Question, a *apppb.QuestionAnswer) error {
	picked, text := a.GetChoices(), a.GetText()
	switch {
	case len(picked) == 0 && text == "":
		return invalid("empty answer to " + q.GetId())
	case len(picked) > 0 && text != "":
		return invalid("pick choices or type an answer, not both")
	case text != "" && !q.GetOther():
		return invalid(q.GetId() + " takes no typed answer")
	case len(text) > maxAnswerText:
		return invalid("a typed answer must be at most 4096 bytes")
	case len(picked) > 1 && !q.GetMultiple():
		return invalid(q.GetId() + " takes one choice")
	}
	for i, c := range picked {
		if slices.Index(picked, c) != i {
			return invalid("choice picked twice: " + c)
		}
		if !slices.ContainsFunc(q.GetChoices(), func(ch *apppb.Choice) bool { return ch.GetLabel() == c }) {
			return invalid("no such choice: " + c)
		}
	}
	return nil
}
