package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// startSettings holds, under startSettingsID, how this Node starts
	// the sessions agents ask for.
	startSettings   = "start-settings"
	startSettingsID = "start"

	// The options a StartRequest is answered with.
	startOption  = "start"
	cancelOption = "cancel"

	// maxStartChoices bounds the choices kept, one per agent.
	maxStartChoices = 64
	// maxStartField bounds a choice's ids and names.
	maxStartField = 256
)

// loadStartSettings reads how this Node starts what agents ask for; by
// default it asks the user each time.
func loadStartSettings(tx state.Tx) (*apppb.StartSettings, error) {
	s := &apppb.StartSettings{}
	b, ok, err := tx.Get(startSettings, startSettingsID)
	if err != nil || !ok {
		return s, err
	}
	return s, proto.Unmarshal(b, s)
}

func (a *App) setStartSettings(tx state.Tx, m *apppb.StartSettings) error {
	if len(m.GetChoices()) > maxStartChoices {
		return invalid("at most 64 choices")
	}
	seen := map[string]bool{}
	for _, c := range m.GetChoices() {
		if err := validStartChoice(c); err != nil {
			return err
		}
		if c.GetPermission() == dangerous {
			return errKeptDangerous
		}
		if seen[c.GetAgent()] {
			return invalid("one choice per agent")
		}
		seen[c.GetAgent()] = true
	}
	return putMessage(tx, startSettings, startSettingsID, m)
}

// remember keeps choice for its agent and starts later sessions without
// asking.
func (a *App) remember(ctx context.Context, choice *apppb.StartChoice) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadStartSettings(tx)
		if err != nil {
			return err
		}
		kept := &apppb.StartChoice{Agent: choice.GetAgent(), Provider: choice.GetProvider(), Model: choice.GetModel(), Effort: choice.GetEffort(), Permission: choice.GetPermission()}
		s.Choices = slices.DeleteFunc(s.GetChoices(), func(c *apppb.StartChoice) bool { return c.GetAgent() == kept.GetAgent() })
		s.Choices = append(s.Choices, kept)
		s.Auto = true
		return a.setStartSettings(tx, s)
	})
}

// errKeptDangerous refuses to keep Dangerous: it is chosen for each
// session, never for the sessions started later.
var errKeptDangerous = invalid("Dangerous is chosen for each session and cannot be kept for later starts")

func validStartAnswer(m *apppb.AnswerRequest) error {
	if len(m.GetAnswers()) > 0 {
		return invalid("a start is answered with an option")
	}
	switch m.GetOptionId() {
	case cancelOption:
		if m.GetStart() != nil || m.GetRemember() {
			return invalid("a start cancelled takes no choice")
		}
		return nil
	case startOption:
		if m.GetStart() == nil {
			return invalid("a start is answered with the choice to start it with")
		}
		if m.GetRemember() && m.GetStart().GetPermission() == dangerous {
			return errKeptDangerous
		}
		return validStartChoice(m.GetStart())
	}
	return invalid("no such option")
}

func validStartChoice(c *apppb.StartChoice) error {
	if c.GetNode() != "" && !validNodeID(c.GetNode()) {
		return invalid("no such node " + c.GetNode())
	}
	if !validAgentID(c.GetAgent()) {
		return invalid("a start names its agent")
	}
	for _, f := range []string{c.GetProvider(), c.GetModel(), c.GetEffort(), c.GetPermission()} {
		if len(f) > maxStartField || !utf8.ValidString(f) {
			return invalid("a start's names are at most 256 bytes of text")
		}
	}
	if c.GetCwd() != "" {
		if err := validDir(c.GetCwd()); err != nil {
			return err
		}
	}
	if len(c.GetTitle()) > maxTitle || !utf8.ValidString(c.GetTitle()) {
		return invalid("title must be at most 200 bytes of text")
	}
	if len(c.GetPrompt()) > maxMessageText || !utf8.ValidString(c.GetPrompt()) {
		return invalid("prompt must be at most 64 KiB of text")
	}
	return nil
}

// confirmStart has the user confirm, or change, the session in asks c to
// start on node, unless this Node starts them without asking; then what
// in leaves out comes from the choice kept for its agent. It reports
// whether the user chose it, which lets it run at a level riskier than
// c's.
func (a *App) confirmStart(ctx context.Context, ask asker, c starter, node string, in *startArgs) (bool, error) {
	var settings *apppb.StartSettings
	if err := a.srv.Update(ctx, func(tx state.Tx) (err error) {
		settings, err = loadStartSettings(tx)
		return err
	}); err != nil {
		return false, err
	}
	agent := cmp.Or(in.Agent, c.agent)
	if settings.GetAuto() {
		kept := keptChoice(settings, agent)
		if kept == nil || in.From != "" {
			return false, nil
		}
		// Only what the defaults of the Node it starts on leave out, and
		// only while they keep its agent.
		in.Kept = &keptChoiceOf{Agent: agent, Provider: cmp.Or(kept.GetProvider(), ownProvider), Model: kept.GetModel(), Effort: kept.GetEffort(), Permission: kept.GetPermission()}
		return false, nil
	}
	plan := a.planStart(ctx, c, node, *in)
	askCtx, cancel := context.WithTimeoutCause(ctx, consentTimeout, errConsentTimeout)
	defer cancel()
	got, err := ask(askCtx, &apppb.Request{Id: uri.NewID().String(), Kind: &apppb.Request_Start{Start: &apppb.StartRequest{
		Choice: plan, Prompt: in.Prompt, Copy: in.From != "",
	}}})
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(askCtx), errConsentTimeout) {
			return false, &state.Rejection{Code: "consent_timeout", Message: fmt.Sprintf("the user did not answer within %s; the request was withdrawn, ask again when they are there", consentTimeout)}
		}
		return false, err
	}
	if got.Option != startOption || got.Start == nil {
		return false, &state.Rejection{Code: "declined", Message: "the user did not start it"}
	}
	choice := got.Start
	if got.Remember {
		if err := a.remember(ctx, choice); err != nil {
			return false, err
		}
	}
	in.Node, in.Agent, in.Model, in.Effort, in.Permission, in.Title = choice.GetNode(), choice.GetAgent(), choice.GetModel(), choice.GetEffort(), choice.GetPermission(), choice.GetTitle()
	in.Provider, in.Via = cmp.Or(choice.GetProvider(), ownProvider), nil
	in.Prompt = cmp.Or(strings.TrimSpace(choice.GetPrompt()), in.Prompt)
	child := choice.GetChild()
	in.Child = &child
	if in.From == "" {
		in.Cwd = choice.GetCwd()
	}
	return true, nil
}

// keptChoiceOf is what the user kept for Agent, for withKept.
type keptChoiceOf struct{ Agent, Provider, Model, Effort, Permission string }

// withKept runs in, started for agent, as the user kept for that agent,
// where neither it nor the defaults say otherwise: on its model where none
// is named, at its effort and level where none is. It reports whether it
// gave the level, which is then the user's, riskier than the starter's or
// not.
func withKept(in *startArgs, agent string) bool {
	k := in.Kept
	in.Kept = nil
	if k == nil || k.Agent != agent {
		return false
	}
	if in.Provider == "" && in.Via == nil {
		in.Provider, in.Model = k.Provider, cmp.Or(in.Model, k.Model)
		if in.Effort == "" {
			in.Effort = k.Effort
		}
	}
	// Never kept here; a kept choice another Node passes may still name it.
	if in.Permission != "" || k.Permission == "" || k.Permission == dangerous {
		return false
	}
	in.Permission = k.Permission
	return true
}

func keptChoice(s *apppb.StartSettings, agent string) *apppb.StartChoice {
	for _, c := range s.GetChoices() {
		if c.GetAgent() == agent {
			return c
		}
	}
	return nil
}

// planStart is how the session in asks for would start on node, as the
// user is shown it: on this Node with what in leaves out filled in as
// starting it would, on another as in gives it.
func (a *App) planStart(ctx context.Context, c starter, node string, in startArgs) *apppb.StartChoice {
	plan := &apppb.StartChoice{Node: node, Agent: in.Agent, Provider: in.Provider, Model: in.Model, Effort: in.Effort, Permission: in.Permission, Cwd: in.Cwd, Title: titleOf(in.Title, in.Prompt), Child: in.Child == nil || *in.Child}
	if _, self := a.self(); node != self.String() {
		return plan
	}
	plan.Agent = cmp.Or(plan.GetAgent(), c.agent)
	if in.From == "" && plan.GetCwd() == "" {
		plan.Cwd = c.cwd
	}
	switch {
	case strings.EqualFold(in.Provider, ownProvider):
		plan.Provider = ""
	case in.Via != nil:
		if bridge, err := a.viaBridge(ctx, *in.Via); err == nil {
			plan.Provider = bridge
		}
	case in.Provider == "" && in.From == "":
		plan.Provider = a.standIn(ctx, plan.GetAgent())
	default:
		if name := plan.GetProvider(); a.namedProvider(ctx, &name) == nil {
			plan.Provider = name
		}
	}
	if plan.GetProvider() != "" && plan.GetModel() == "" {
		plan.Model, plan.Effort = a.lastModelOn(ctx, plan.GetAgent(), plan.GetProvider(), plan.GetEffort())
	}
	if in.fitEffort {
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			if !a.hasEffort(tx, plan.GetAgent(), plan.GetProvider(), plan.GetModel(), plan.GetEffort()) {
				plan.Effort = ""
			}
			return nil
		})
	}
	if agent := a.agent(plan.GetAgent()); agent != nil && plan.GetPermission() == "" {
		plan.Permission = startLevel(agent, c.limit)
	}
	return plan
}
