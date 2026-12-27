package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/agy"
	"github.com/openvandra/vandra/internal/app/agyacp"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/app/codex"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/app/omp"
	"github.com/openvandra/vandra/internal/app/pi"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/node"
)

// pluginCommand is the subcommand a Node runs an agent Vandra ships as a
// plugin with; it is not for people to run.
const pluginCommand = "agent-plugin"

// shipped are the agents Vandra ships as plugins, by id.
var shipped = map[string]agentplugin.Open{
	"agy": agy.Open,
	"agy-acp": func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		path, err := init.Command("agy")
		if err != nil {
			return nil, err
		}
		holds, h, err := acpHolds(init.Dir)
		if err != nil {
			return nil, err
		}
		return agyacp.New(ctx, agyacp.Config{Path: path, Dir: init.Dir, Version: buildVersion(), AgyVersion: init.Version, Holds: holds, Holder: h})
	},
	"omp": func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		path := ""
		if init.Program != "" {
			var err error
			if path, err = init.Command("omp"); err != nil {
				return nil, err
			}
		}
		holds, h, err := acpHolds(init.Dir)
		if err != nil {
			return nil, err
		}
		return omp.New(ctx, omp.Config{Path: path, Dir: init.Dir, Version: buildVersion(), Holds: holds, Holder: h})
	},
	"pi": func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		dir := init.Dir
		cmd, err := init.Command("pi")
		if err != nil {
			return nil, err
		}
		p, err := pi.New(dir, cmd)
		if err != nil {
			return nil, err
		}
		p.Holds = filepath.Join(node.HoldsDir(filepath.Dir(filepath.Dir(dir))), "pi")
		if p.Holder, err = agentHolder(); err != nil {
			return nil, err
		}
		// One too old cannot run, as one not installed.
		if err := p.CheckVersion(ctx); err != nil {
			return nil, err
		}
		return p, nil
	},
	"codex": func(_ context.Context, init agentplugin.Init) (app.Agent, error) {
		cmd, err := init.Command("codex")
		if err != nil {
			return nil, err
		}
		c, err := codex.New(cmd)
		if err != nil {
			return nil, err
		}
		c.EngineState = filepath.Join(init.Dir, "engine")
		return c, nil
	},
	"claude": func(_ context.Context, init agentplugin.Init) (app.Agent, error) {
		dir := init.Dir
		cmd, err := init.Command("claude")
		if err != nil {
			return nil, err
		}
		c, err := claude.New(cmd)
		if err != nil {
			return nil, err
		}
		// startPlugin gives the plugin <node dir>/agents/claude; Claude
		// Code's uploads and holders stay with the Node, so the holders
		// an upgrade leaves running outlive this process for the next.
		nodeDir := filepath.Dir(filepath.Dir(dir))
		c.Files = node.UploadsDir(nodeDir)
		c.Engine = filepath.Join(dir, "engine")
		c.Vault = init.Vault
		if c.Vault != "" {
			sweepRAMLinks(c.Projects, c.Engine)
		}
		if err := c.PrepareEngine(); err != nil {
			return nil, err
		}
		c.Holds = node.HoldsDir(nodeDir)
		if c.Holder, err = agentHolder(); err != nil {
			return nil, err
		}
		return c, nil
	},
	"fake": func(_ context.Context, init agentplugin.Init) (app.Agent, error) {
		dir := init.Dir
		transcripts := filepath.Join(dir, "transcripts")
		if err := os.MkdirAll(transcripts, 0o700); err != nil {
			return nil, err
		}
		return fakeagent.Agent{Dir: transcripts, Delay: 80 * time.Millisecond}, nil
	},
}

// runAgentPlugin serves a shipped agent on standard input and output.
func runAgentPlugin(args []string) error {
	var open agentplugin.Open
	// Standard output is the protocol's: what is logged goes to standard
	// error, which the Node logs. An Exit's plugins answer others' turns:
	// only registered events, as JSON, which the Exit relays.
	exit := len(args) > 0 && (args[0] == "exit" || args[0] == "exit-personal")
	if exit {
		// Before anything of the plugin runs, so nothing it starts inherits
		// tracing, and before it logs.
		bridge.QuietProcess()
		slog.SetDefault(slog.New(bridge.FilterDiagnostics(slog.NewJSONHandler(diagnostics, nil))))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	}
	if len(args) == 3 && exit {
		var err error
		if open, err = openExitPlugin(args[1], args[0] == "exit-personal", args[2]); err != nil {
			return err
		}
	} else if len(args) > 0 && args[0] == acpPlugin {
		id, argv, err := acpArgs(args[1:])
		if err != nil {
			return err
		}
		open = openACPPlugin(id, argv)
	} else {
		if len(args) != 1 {
			return errors.New("usage: vandra " + pluginCommand + " <agent>, or " + acpPlugin + " <id> -- <command>")
		}
		var ok bool
		if open, ok = shipped[args[0]]; !ok {
			return fmt.Errorf("unknown agent %q", args[0])
		}
	}
	return agentplugin.Serve(open, os.Stdin, os.Stdout)
}

// acpPlugin is the shipped plugin that runs any agent speaking the Agent
// Client Protocol, given its id and command: "acp <id> -- <command>".
const acpPlugin = "acp"

func acpHolds(dir string) (string, []string, error) {
	h, err := agentHolder()
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(node.HoldsDir(filepath.Dir(filepath.Dir(dir))), "acp"), h, nil
}

func openACPPlugin(name string, argv []string) agentplugin.Open {
	return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		if len(argv) == 0 || argv[0] == "" {
			return nil, errors.New("acpagent: no program to run")
		}
		if init.Program != "" {
			cmd, err := init.Command(argv[0])
			if err != nil {
				return nil, err
			}
			argv = append([]string{cmd}, argv[1:]...)
		}
		holds, h, err := acpHolds(init.Dir)
		if err != nil {
			return nil, err
		}
		return acpagent.New(ctx, acpagent.Config{
			Name:    name,
			Command: acp.Command{Path: argv[0], Args: argv[1:], Dir: init.Dir},
			Dir:     init.Dir,
			Version: buildVersion(),
			Holds:   holds,
			Holder:  h,
		})
	}
}

// acpArgs reads the id and command the ACP plugin is given, each argument
// as it is.
func acpArgs(args []string) (id string, argv []string, err error) {
	if len(args) < 3 || args[1] != "--" || args[0] == "" {
		return "", nil, errors.New("usage: vandra " + pluginCommand + " " + acpPlugin + " <id> -- <command>")
	}
	return args[0], args[2:], nil
}

// pluginArgv is the command that runs the plugin of l, exe being this
// program, and the program the plugin is to run, if it is told one.
func pluginArgv(exe string, l app.AgentLaunch) ([]string, string, error) {
	switch {
	case l.ACP:
		return append([]string{exe, pluginCommand, acpPlugin, l.ID, "--"}, l.Argv...), "", nil
	case l.Plugin != "":
		if _, ok := shipped[l.Plugin]; !ok {
			return nil, "", fmt.Errorf("no shipped plugin %q", l.Plugin)
		}
		// A shipped plugin runs the program chosen; a custom one is it.
		return []string{exe, pluginCommand, l.Plugin}, l.Program, nil
	}
	return l.Argv, "", nil
}

// startPlugin runs the command argv as the agent id's plugin, its files
// under the Node's dir, told what init says of the program to run.
func startPlugin(ctx context.Context, id string, argv []string, dir string, init agentplugin.Init) (*agentplugin.Plugin, error) {
	own := filepath.Join(dir, "agents", id)
	if err := os.MkdirAll(own, 0o700); err != nil {
		return nil, err
	}
	init.Dir = own
	return agentplugin.Start(ctx, id, argv, init)
}

// externalPlugin names an agent Vandra does not ship and the command that
// runs it as a plugin.
type externalPlugin struct {
	id   string
	argv []string
}

// parsePlugin reads a --plugin value, "id=command" with command's
// arguments separated by spaces.
func parsePlugin(spec string) (externalPlugin, error) {
	id, command, ok := strings.Cut(spec, "=")
	if !ok {
		return externalPlugin{}, fmt.Errorf("plugin %q is not id=command", spec)
	}
	argv := strings.Fields(command)
	if id == "" || len(argv) == 0 {
		return externalPlugin{}, fmt.Errorf("plugin %q is not id=command", spec)
	}
	if _, shipped := shipped[id]; shipped {
		return externalPlugin{}, fmt.Errorf("plugin id %q is one Vandra ships", id)
	}
	return externalPlugin{id: id, argv: argv}, nil
}

func validateAgentsFlag(names string) error {
	if names == "auto" {
		return nil
	}
	for _, name := range strings.Split(names, ",") {
		switch name {
		case "claude", "codex", "pi", "agy", "agy-acp", "omp", "fake":
		default:
			return fmt.Errorf("unknown agent %q", name)
		}
	}
	return nil
}

// agentManagement is how the Node manages its agents, as its --agents and
// --plugin flags say: "auto" adds the catalog's agents found installed;
// a list adds those named alone. Each is added once: one removed since
// stays removed.
func agentManagement(names string, plugins, acps []string, dir string, signIn app.NativeSignIn) (*app.AgentManagement, error) {
	if err := validateAgentsFlag(names); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	m := &app.AgentManagement{Automatic: names == "auto", Launch: launcher(exe, dir, signIn)}
	if names != "auto" {
		for _, name := range strings.Split(names, ",") {
			switch name {
			case "claude", "codex", "pi", "agy", "agy-acp", "omp":
				m.Given = append(m.Given, app.GivenAgent{ID: name, Recipe: name})
			case "fake":
				m.Given = append(m.Given, app.GivenAgent{ID: name, Name: "Fake agent", Argv: []string{exe, pluginCommand, name}})
			}
		}
	}
	for _, spec := range plugins {
		ext, err := parsePlugin(spec)
		if err != nil {
			return nil, err
		}
		m.Given = append(m.Given, app.GivenAgent{ID: ext.id, Argv: ext.argv})
	}
	for _, spec := range acps {
		ext, err := parsePlugin(spec)
		if err != nil {
			return nil, err
		}
		m.Given = append(m.Given, app.GivenAgent{ID: ext.id, Argv: ext.argv, ACP: true})
	}
	return m, nil
}

// launcher starts the plugins of the agents the Node manages, exe being
// this program, their files under the Node's dir.
func launcher(exe, dir string, signIn app.NativeSignIn) func(context.Context, app.AgentLaunch) (app.Agent, error) {
	return func(ctx context.Context, l app.AgentLaunch) (app.Agent, error) {
		argv, program, err := pluginArgv(exe, l)
		if err != nil {
			return nil, err
		}
		targetDir := dir
		if l.Dir != "" {
			targetDir = l.Dir
		}
		p, err := startPlugin(ctx, l.ID, argv, targetDir, agentplugin.Init{Program: program, Path: l.Path, Version: l.Version, ExtraEnv: signIn.Env(l.Plugin)})
		if err != nil {
			return nil, err
		}
		return p, nil
	}
}
