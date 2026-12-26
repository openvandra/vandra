package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/app/internal/netroute"
	"github.com/openvandra/vandra/internal/apppb"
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
					return plannedOperation{}, canceledPlanning()
				}
				if problem := q.Problem(out); problem != "" {
					return plannedOperation{}, &agentops.Failure{Code: "prerequisite", Message: "it " + problem}
				}
			}
		}
		env := installerBaseEnv(path)
		client, route := fetcher.HTTPClient(ctx)
		env = append(append(env, route.Env()...), method.Env...)
		plan := plannedOperation{}
		if !route.Direct() || len(route.Skipped) > 0 {
			plan.Notes = append(plan.Notes, "Reaching the internet "+route.String()+".")
		}
		src := method.LatestFor(r.Channel(home, os.Getenv))
		v := agentcatalog.Vars{Package: method.Package, Version: src.Channel, Prefix: op.GetPrefix()}
		// What it learned last will do while the source backs off.
		if latest, _ := fetcher.Latest(ctx, src); latest != "" {
			v.Version = latest
		} else if ctx.Err() != nil {
			return plannedOperation{}, canceledPlanning()
		}
		tag := src.Channel
		if tag == "" {
			tag = "latest"
		}
		if v.Version == "" {
			v.Version = tag
		}
		update := op.GetAction() == apppb.AgentAction_AGENT_ACTION_UPDATE
		if method.Registry != "" {
			installed := ""
			if update {
				installed = inst.GetVersion()
			}
			inUse := registryInUse(ctx, agentfind.LookIn(path, "npm"), env, dir)
			choice, err := chooseRegistry(ctx, fetcher, inUse, method.Registry, tag, v.Version, installed, method.TakesVersion())
			if ctx.Err() != nil {
				return plannedOperation{}, canceledPlanning()
			}
			if err != nil {
				return plannedOperation{}, err
			}
			v.Version = choice.Version
			env = append(env, choice.Env...)
			if choice.Note != "" {
				plan.Notes = append(plan.Notes, choice.Note+".")
			}
		}
		plan.Version = v.Version
		// An update by the program itself needs no installer downloaded.
		if method.Script != "" && (!update || agentcatalog.Names(method.Update, "{script}")) {
			s, err := agentcatalog.DownloadScript(ctx, client, goos, r.ID, method.Method)
			if err != nil {
				return plannedOperation{}, &agentops.Failure{Code: "exited", Message: err.Error() + ", asked " + route.String()}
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
		plan.Spec = agentops.Spec{Argv: argv, Env: env, Dir: dir}
		return plan, nil
	}
}

// installerBaseEnv is what an installer, or the npm asked which registry
// it uses, runs with: path, and installerEnv of the Node's.
func installerBaseEnv(path []string) []string {
	env := []string{"PATH=" + strings.Join(path, string(os.PathListSeparator)), "NO_COLOR=1", "npm_config_update_notifier=false", "HOMEBREW_NO_AUTO_UPDATE=1"}
	for _, name := range installerEnv {
		if val, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+val)
		}
	}
	return env
}

func canceledPlanning() error {
	return &agentops.Failure{Code: "canceled", Message: "canceled before its installer ran"}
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
	route := &netroute.Detector{Getenv: os.Getenv, Login: finder.LoginEnv, System: netroute.System}
	fetcher := &agentcatalog.Fetcher{GOOS: goos, GOARCH: runtime.GOARCH, Net: route}
	m := newManager(a, agentcatalog.For(goos), finder.Find, c.Launch, c.Given)
	m.observe = finder.Observe
	m.automatic = c.Automatic
	m.plan = catalogPlanner(goos, fetcher, home)
	// The npm the Node's user runs, as an installer for a recipe with an
	// npm method finds it.
	npmPath := append(agentcatalog.NPMDirs(goos, home, os.Getenv), filepath.SplitList(os.Getenv("PATH"))...)
	m.check = mirroredChecker(fetcher.Check, fetcher, func(ctx context.Context) string {
		path := append(slices.Clone(npmPath), finder.LoginDirs(ctx)...)
		return registryInUse(ctx, agentfind.LookIn(path, "npm"), installerBaseEnv(path), home)
	})
	m.newer = agentcatalog.Newer
	m.dirs = func(r agentcatalog.Recipe) []string { return r.Dirs(goos, home, os.Getenv) }
	m.native = func(r agentcatalog.Recipe) []string { return r.Native(goos, home, os.Getenv) }
	m.source = func(r agentcatalog.Recipe, method agentcatalog.Method) agentcatalog.Source {
		return method.LatestFor(r.Channel(home, os.Getenv))
	}
	return m
}
