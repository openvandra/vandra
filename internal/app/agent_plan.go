package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/agentcatalog"
	"github.com/Bowl42/vandra/internal/app/internal/agentfind"
	"github.com/Bowl42/vandra/internal/app/internal/agentops"
	"github.com/Bowl42/vandra/internal/apppb"
)

// installerEnv are the variables an installer is given of the Node's:
// where things are and how to speak, never a credential.
var installerEnv = []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "TEMP", "TMP", "BUN_INSTALL",
	"SystemRoot", "SYSTEMDRIVE", "WINDIR", "ComSpec", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData", "ProgramFiles", "ProgramFiles(x86)"}

// catalogPlanner plans installers from the catalog's recipes on goos,
// resolving the release to install with fetcher.
func catalogPlanner(goos string, fetcher *agentcatalog.Fetcher, home string) planner {
	return func(ctx context.Context, op *apppb.AgentOperation, r agentcatalog.Recipe, method agentcatalog.Method, inst *apppb.AgentInstallation, dir string) (plannedOperation, error) {
		path := searchPath(r, inst, goos, home)
		for _, q := range method.Requires {
			found := agentfind.LookIn(path, q.Program)
			if found == "" {
				return plannedOperation{}, &agentops.Failure{Code: "prerequisite", Message: "it needs " + q.Program + ", which is not installed"}
			}
			if q.Min != "" {
				out := agentfind.VersionOutput(ctx, found)
				if ctx.Err() != nil {
					return plannedOperation{}, &agentops.Failure{Code: "canceled", Message: "canceled before its installer ran"}
				}
				if problem := q.Problem(out); problem != "" {
					return plannedOperation{}, &agentops.Failure{Code: "prerequisite", Message: "it " + problem}
				}
			}
		}
		src := method.LatestFor(r.Channel(home, os.Getenv))
		v := agentcatalog.Vars{Package: method.Package, Version: src.Channel, Prefix: op.GetPrefix()}
		if latest, err := fetcher.Latest(ctx, src); err == nil && latest != "" {
			v.Version = latest
		} else if ctx.Err() != nil {
			return plannedOperation{}, &agentops.Failure{Code: "canceled", Message: "canceled before its installer ran"}
		}
		if v.Version == "" {
			v.Version = "latest"
		}
		plan := plannedOperation{Version: v.Version}
		update := op.GetAction() == apppb.AgentAction_AGENT_ACTION_UPDATE
		// An update by the program itself needs no installer downloaded.
		if method.Script != "" && (!update || agentcatalog.Names(method.Update, "{script}")) {
			s, err := agentcatalog.DownloadScript(ctx, nil, goos, r.ID, method.Method)
			if err != nil {
				return plannedOperation{}, &agentops.Failure{Code: "exited", Message: err.Error()}
			}
			v.Script, plan.Cleanup = s.Path, func() { _ = s.Remove() }
		}
		var argv []string
		var err error
		if update {
			v.Prefix, v.Program = inst.GetPrefix(), inst.GetPath()
			argv, err = method.UpdateArgv(v)
		} else {
			if v.Prefix != "" {
				err = os.MkdirAll(v.Prefix, 0o755)
			}
			if err == nil {
				argv, err = method.InstallArgv(v)
			}
		}
		if err != nil {
			if plan.Cleanup != nil {
				plan.Cleanup()
			}
			return plannedOperation{}, &agentops.Failure{Code: "unsupported", Message: err.Error()}
		}
		if len(argv) > 0 && !filepath.IsAbs(argv[0]) {
			if found := agentfind.LookIn(path, argv[0]); found != "" {
				argv[0] = found
			}
		}
		env := append([]string{"PATH=" + strings.Join(path, string(os.PathListSeparator)), "NO_COLOR=1", "npm_config_update_notifier=false", "HOMEBREW_NO_AUTO_UPDATE=1"}, method.Env...)
		for _, name := range installerEnv {
			if val, ok := os.LookupEnv(name); ok {
				env = append(env, name+"="+val)
			}
		}
		plan.Spec = agentops.Spec{Argv: argv, Env: env, Dir: dir}
		return plan, nil
	}
}

// searchPath is where an installer for r looks for programs: beside the
// runtime of the installation it updates, the directories r's methods
// install to, then the Node's own search path.
func searchPath(r agentcatalog.Recipe, inst *apppb.AgentInstallation, goos, home string) []string {
	var path []string
	if rt := inst.GetRuntime(); rt != "" {
		path = append(path, filepath.Dir(rt))
	}
	path = append(path, r.Dirs(goos, home, os.Getenv)...)
	return append(path, filepath.SplitList(os.Getenv("PATH"))...)
}

// ownManager is the manager of an App that manages its agents as c says,
// on this machine.
func (a *App) ownManager(c *AgentManagement) *manager {
	goos := runtime.GOOS
	home, _ := os.UserHomeDir()
	finder := agentfind.New()
	fetcher := &agentcatalog.Fetcher{GOOS: goos, GOARCH: runtime.GOARCH}
	m := newManager(a, agentcatalog.For(goos), finder.Find, c.Launch, c.Given)
	m.observe = finder.Observe
	m.automatic = c.Automatic
	m.plan = catalogPlanner(goos, fetcher, home)
	m.check = fetcher.Check
	m.newer = agentcatalog.Newer
	m.dirs = func(r agentcatalog.Recipe) []string { return r.Dirs(goos, home, os.Getenv) }
	m.native = func(r agentcatalog.Recipe) []string { return r.Native(goos, home, os.Getenv) }
	m.source = func(r agentcatalog.Recipe, method agentcatalog.Method) agentcatalog.Source {
		return method.LatestFor(r.Channel(home, os.Getenv))
	}
	return m
}
