// Package agy exposes Antigravity's interactive CLI as a project terminal.
package agy

import (
	"context"
	"errors"
	"os"
	"runtime"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/agyacp"
	"github.com/openvandra/vandra/internal/app/agyplan"
	"github.com/openvandra/vandra/internal/apppb"
)

type agent struct {
	program, dir string
	plan         *agyplan.Reader
}

func Open(_ context.Context, init agentplugin.Init) (app.Agent, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return nil, errors.New("native agent terminals require Linux or macOS")
	}
	path, err := init.Command("agy")
	if err != nil {
		return nil, err
	}
	plan := &agyplan.Reader{Path: path, Version: init.Version, Dir: init.Dir,
		// Signed in with an API key, agy has no plan to read.
		Skip: func() bool { return agyacp.SignsInWithKey("", os.Environ()) }}
	return agent{program: path, dir: init.Dir, plan: plan}, nil
}

func (a agent) TerminalProgram() string { return a.program }

func (agent) TerminalPromptFlag() string { return "--prompt-interactive" }

func (agent) TerminalResumeFlag() string { return "--conversation" }

func (agent) Turn(context.Context, app.SessionRef, app.Prompt, app.Output) error {
	return errors.New("open the Antigravity terminal to send input")
}
func (a agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	return agyplan.History(ctx, a.program, a.dir, nil, limit)
}
func (agent) Permissions() []*apppb.PermissionLevel { return nil }
func (a agent) Transcript(s app.SessionRef) app.Transcript {
	if s.Native == "" {
		return acpagent.SavedTranscript(a.dir, s.ID)
	}
	return acpagent.SavedTranscript(a.dir, s.Native)
}
func (agent) Project(b []byte) ([]*apppb.Item, error) { return acpagent.ProjectLine(b) }

func (agent) RestrictsUses() {}

var _ app.PlanReader = agent{}

// Close ends a plan read under way: the plugin is ending.
func (a agent) Close() { a.plan.Close() }

// PlanLimits reads the plan of agy's sign-in when asked: its turns run in
// its own terminal, so none ends here to read it after.
func (a agent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	return a.plan.PlanLimits(ctx, afterTurn)
}

func (agent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return &apppb.AgentAccount{}, &apppb.AgentRestrictions{
		Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON},
		Reason: "Antigravity is available only in its interactive terminal.",
	}, nil
}
