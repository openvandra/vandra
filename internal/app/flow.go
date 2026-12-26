package app

import (
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

const maxFlowSteps = 16

// Start and enqueue in one transaction. Sending from the client one at a
// time could start a later step on an idle session after a failed turn.
func (a *App) startFlow(tx state.Tx, peer keywire.Peer, m *apppb.StartFlow) error {
	if !device(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only devices can start flows"}
	}
	if len(m.Prompts) < 2 || len(m.Prompts) > maxFlowSteps {
		return invalid("a flow needs 2 to 16 prompts")
	}
	var pause [maxFlowSteps]bool
	for _, n := range m.PauseBefore {
		if n < 2 || n > uint32(len(m.Prompts)) || pause[n-1] {
			return invalid("pause_before must name distinct steps from 2 through the last step")
		}
		pause[n-1] = true
	}
	total := 0
	for _, text := range m.Prompts {
		total += len(text)
		if !validFlowText(text) || len(text) > maxPrompt || total > 256<<10 {
			return invalid("each prompt needs 1 to 65536 bytes of text and the flow at most 262144 bytes")
		}
	}
	if err := a.create(tx, &apppb.CreateSession{
		Id: m.Id, Title: m.Title, Cwd: m.Cwd, Agent: m.Agent, Prompt: m.Prompts[0],
		Permission: m.Permission, Provider: m.Provider, Model: m.Model, Effort: m.Effort,
	}); err != nil {
		return err
	}
	if err := a.sendOwn(tx, peer, nil, &apppb.SendMessage{SessionId: m.Id, Text: m.Prompts[0]}); err != nil {
		return err
	}
	s, err := loadSession(tx, m.Id)
	if err != nil {
		return err
	}
	s.PromptFlow = true
	if err := saveSession(tx, s); err != nil {
		return err
	}
	for _, text := range m.Prompts[1:] {
		step := &apppb.QueuedMessage{Text: text, Sender: peer.Key.String(), FlowStep: true}
		if _, err := a.submit(tx, s, step, false); err != nil {
			return err
		}
	}
	q, err := loadQueue(tx, m.Id)
	if err != nil {
		return err
	}
	if first := q.starting(); first != nil {
		q.index.Flow = []*apppb.FlowStep{{Entry: first.Id}}
	}
	for _, id := range q.index.Order {
		q.index.Flow = append(q.index.Flow, &apppb.FlowStep{Entry: id, PauseBefore: pause[len(q.index.Flow)]})
	}
	return q.save()
}

func validFlowText(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.ContainsRune(text, 0)
}

func checkFlowDecision(step *apppb.FlowStep, prompt string, decision *apppb.FlowDecision) error {
	if !step.PauseBefore {
		return invalid("a decision requires a paused flow step")
	}
	if decision.Prompt != prompt {
		return invalid("the flow prompt changed, review the step before continuing")
	}
	if !validFlowText(decision.Text) || len(prompt)+2+len(decision.Text) > maxPrompt {
		return invalid("a decision needs text and must fit in the 65536-byte step prompt")
	}
	return nil
}

func (q *sessionQueue) finishFlowEntry(entry int64, turn string) {
	for i, step := range q.index.Flow {
		if step.Entry == entry {
			step.Turn, step.Removed = turn, turn == ""
			// A checkpoint can be dropped while earlier steps are still
			// queued. Keep it at the same boundary in the original flow.
			if step.Removed && (q.starting().GetId() == entry || step.PauseBefore) {
				pauseNextFlowStep(q.index.Flow[i+1:])
			}
			return
		}
	}
}

func nextFlowStep(steps []*apppb.FlowStep) *apppb.FlowStep {
	for _, step := range steps {
		if !step.Removed && step.Turn == "" {
			return step
		}
	}
	return nil
}

func pauseNextFlowStep(steps []*apppb.FlowStep) {
	if next := nextFlowStep(steps); next != nil {
		next.PauseBefore = true
	}
}

// A successful turn elsewhere in the conversation cannot supply a missing
// result. Leave the next step to a device even across a Node restart.
func pauseFailedFlow(tx state.Tx, session, turn string) error {
	q, err := loadQueue(tx, session)
	if err != nil {
		return err
	}
	for i, step := range q.index.Flow {
		if step.Turn == turn {
			pauseNextFlowStep(q.index.Flow[i+1:])
			return q.save()
		}
	}
	return nil
}

// The first step is a person's message, so it lacks the scheduled flag.
func (q *sessionQueue) flowEntry(id int64) bool {
	return slices.ContainsFunc(q.index.Flow, func(step *apppb.FlowStep) bool { return step.Entry == id })
}

// A device may move other work around steps, keeping the flow in order.
func (q *sessionQueue) orderedFlow(order []int64) bool {
	last := -1
	for _, step := range q.index.Flow {
		if i := slices.Index(order, step.Entry); i >= 0 {
			if i < last {
				return false
			}
			last = i
		}
	}
	return true
}
