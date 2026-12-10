package app

import (
	"context"
	"path/filepath"
	"regexp"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The runtime collections of agent management, as app.proto describes
// them; "agent-configs" and "agent-operations" are durable.
const (
	agentCatalog       = "agent-catalog"
	agentInstallations = "agent-installations"
)

// Bounds on what the agent management commands carry.
const (
	maxAgentName  = 200
	maxExecutable = 1024
	maxAgentArgs  = 32
	maxAgentArg   = 1024
	// maxInstallationID is the length of an AgentInstallation id.
	maxInstallationID = 16
)

var agentIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// agentManager carries out the agent management commands once they are
// authorized and well formed: it owns the agents' configuration,
// installations, operations and generations.
type agentManager interface {
	Add(tx state.Tx, by Origin, m *apppb.AddAgent) error
	Configure(tx state.Tx, by Origin, m *apppb.ConfigureAgent) error
	Remove(tx state.Tx, by Origin, m *apppb.RemoveAgent) error
	Refresh(tx state.Tx, by Origin, m *apppb.RefreshAgents) error
	Install(tx state.Tx, by Origin, m *apppb.InstallAgent) error
	Update(tx state.Tx, by Origin, m *apppb.UpdateAgent) error
	Cancel(tx state.Tx, by Origin, m *apppb.CancelAgentOperation) error
	// SignIn runs agent's own sign-in for by until it ends or ctx does,
	// sending its events to by alone.
	SignIn(ctx context.Context, by Origin, m *apppb.AgentSignIn, send func(*apppb.AgentSignInEvent) error) error
}

func (a *App) manageCommands() map[string]state.CommandHandler {
	return map[string]state.CommandHandler{
		"agent.add":             manageHandler(a, checkAddAgent, agentManager.Add),
		"agent.configure":       a.configureAgentCmd,
		"agent.remove":          manageHandler(a, func(m *apppb.RemoveAgent) error { return checkAgentID(m.GetId()) }, agentManager.Remove),
		"agent.refresh":         manageHandler(a, checkRefreshAgents, agentManager.Refresh),
		"agent.install":         manageHandler(a, checkInstallAgent, agentManager.Install),
		"agent.update":          manageHandler(a, checkUpdateAgent, agentManager.Update),
		"agent.cancelOperation": manageHandler(a, checkCancelOperation, agentManager.Cancel),
	}
}

func (a *App) configureAgentCmd(_ context.Context, c state.Call) error {
	m := &apppb.ConfigureAgent{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	if m.AntigravityAcp != nil && m.GetId() == "" {
		if m.GetExpectedRevision() != 0 || m.Name != nil || m.Enabled != nil || m.Installation != nil || m.Path != nil {
			return invalid("agent id is required to configure an agent")
		}
		return a.saveAntigravityMode(c.Tx, c.Peer, m.GetAntigravityAcp())
	}
	by := originOf(c.Peer)
	if err := mayManageAgents(by); err != nil {
		return err
	}
	if err := checkConfigureAgent(m); err != nil {
		return err
	}
	if a.manager == nil {
		return noManager()
	}
	if err := a.manager.Configure(c.Tx, by, m); err != nil {
		return err
	}
	if m.AntigravityAcp != nil {
		return a.saveAntigravityMode(c.Tx, c.Peer, m.GetAntigravityAcp())
	}
	return nil
}

// manageHandler authorizes a command by who submitted it, then decodes and
// checks its payload as M and hands it to the manager.
func manageHandler[M any, PM interface {
	*M
	proto.Message
}](a *App, check func(PM) error, do func(agentManager, state.Tx, Origin, PM) error) state.CommandHandler {
	return func(_ context.Context, c state.Call) error {
		by := originOf(c.Peer)
		if err := mayManageAgents(by); err != nil {
			return err
		}
		m := PM(new(M))
		if err := proto.Unmarshal(c.Payload, m); err != nil {
			return invalid("malformed payload")
		}
		if err := check(m); err != nil {
			return err
		}
		if a.manager == nil {
			return noManager()
		}
		return do(a.manager, c.Tx, by, m)
	}
}

// signIn serves channel "agent.signIn".
func (a *App) signIn(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	by := originOf(peer)
	if err := mayManageAgents(by); err != nil {
		return err
	}
	var m apppb.AgentSignIn
	if proto.Unmarshal(payload, &m) != nil {
		return invalid("malformed payload")
	}
	if err := checkAgentID(m.GetAgent()); err != nil {
		return err
	}
	if a.manager == nil {
		return noManager()
	}
	return a.manager.SignIn(ctx, by, &m, func(e *apppb.AgentSignInEvent) error {
		b, err := proto.Marshal(e)
		if err != nil {
			return err
		}
		return ch.Send(ctx, b)
	})
}

func noManager() error {
	return &state.Rejection{Code: "unavailable", Message: "this Node does not manage agents"}
}

func checkAgentID(id string) error {
	if !agentIDPattern.MatchString(id) {
		return invalid("an agent id is 1 to 32 characters of a-z, 0-9 and -, starting with a letter")
	}
	return nil
}

func checkAgentName(name string) error {
	if len(name) > maxAgentName {
		return invalid("an agent's name is at most 200 bytes")
	}
	return nil
}

func checkAddAgent(m *apppb.AddAgent) error {
	if err := checkAgentID(m.GetId()); err != nil {
		return err
	}
	if err := checkAgentName(m.GetName()); err != nil {
		return err
	}
	switch s := m.GetSource().(type) {
	case *apppb.AddAgent_Recipe:
		if m.Path != nil {
			if err := checkProgramPath(m.GetPath()); err != nil {
				return err
			}
		}
		return checkAgentID(s.Recipe)
	case *apppb.AddAgent_Custom:
		if m.Path != nil {
			return invalid("a custom agent's executable is its program")
		}
		return checkCustomAgent(s.Custom)
	}
	return invalid("an agent needs a recipe or a custom program")
}

// checkProgramPath checks a program's path a person gave: absolute, clean
// and at most maxExecutable bytes, or empty.
func checkProgramPath(path string) error {
	if path == "" {
		return nil
	}
	if len(path) > maxExecutable || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return invalid("a program's path is absolute, at most 1024 bytes")
	}
	return nil
}

func checkCustomAgent(c *apppb.CustomAgent) error {
	if c.GetExecutable() == "" || len(c.GetExecutable()) > maxExecutable {
		return invalid("a custom agent's executable is 1 to 1024 bytes")
	}
	if len(c.GetArgs()) > maxAgentArgs {
		return invalid("a custom agent has at most 32 arguments")
	}
	for _, arg := range c.GetArgs() {
		if len(arg) > maxAgentArg {
			return invalid("a custom agent's argument is at most 1024 bytes")
		}
	}
	return nil
}

func checkConfigureAgent(m *apppb.ConfigureAgent) error {
	if err := checkAgentID(m.GetId()); err != nil {
		return err
	}
	if err := checkAgentName(m.GetName()); err != nil {
		return err
	}
	if m.Path != nil && m.Installation != nil {
		return invalid("choose a path or an installation, not both")
	}
	if err := checkProgramPath(m.GetPath()); err != nil {
		return err
	}
	return checkInstallationID(m.GetInstallation(), true)
}

func checkRefreshAgents(m *apppb.RefreshAgents) error {
	if m.GetAgent() == "" {
		return nil
	}
	return checkAgentID(m.GetAgent())
}

func checkInstallAgent(m *apppb.InstallAgent) error {
	if !validID(m.GetOperationId()) {
		return invalid("an operation id is 26 lowercase base32 characters")
	}
	if m.GetMethod() == apppb.InstallMethod_INSTALL_METHOD_UNSPECIFIED {
		return invalid("an install needs a method")
	}
	return checkAgentID(m.GetAgent())
}

func checkUpdateAgent(m *apppb.UpdateAgent) error {
	if !validID(m.GetOperationId()) {
		return invalid("an operation id is 26 lowercase base32 characters")
	}
	if err := checkAgentID(m.GetAgent()); err != nil {
		return err
	}
	return checkInstallationID(m.GetInstallation(), false)
}

func checkCancelOperation(m *apppb.CancelAgentOperation) error {
	if !validID(m.GetId()) {
		return invalid("an operation id is 26 lowercase base32 characters")
	}
	return nil
}

// checkInstallationID checks an AgentInstallation id: 16 lowercase hex
// digits, or empty where empty may be.
func checkInstallationID(id string, empty bool) error {
	if id == "" && empty {
		return nil
	}
	if len(id) != maxInstallationID {
		return invalid("an installation id is 16 lowercase hex digits")
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return invalid("an installation id is 16 lowercase hex digits")
		}
	}
	return nil
}
