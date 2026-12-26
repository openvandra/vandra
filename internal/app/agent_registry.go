package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// registryTimeout and registryOutput bound asking npm which registry it
// uses: a URL, so an answer longer is none.
const (
	registryTimeout = 15 * time.Second
	registryOutput  = 4 << 10
)

// registryInUse is the registry the npm at npm uses, run with env in
// dir as the installer would be, as the user's .npmrc or a tool such as
// nrm set it; "" if it would not say.
func registryInUse(ctx context.Context, npm string, env []string, dir string) string {
	if npm == "" {
		return ""
	}
	argv, err := agentprocess.Argv([]string{npm, "config", "get", "registry"})
	if err != nil {
		return ""
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = env, dir
	out, err := agentprocess.Bounded(ctx, cmd, false, registryTimeout, registryOutput)
	if err != nil {
		return ""
	}
	reg := strings.TrimSpace(string(out))
	if u, err := url.Parse(reg); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return reg
}

// registryAsker asks npm registries what they publish.
type registryAsker interface {
	HasRelease(ctx context.Context, base, pkg, version string) error
	RegistryTag(ctx context.Context, base, pkg, tag string) (string, error)
}

// registryChoice is where an installer that fetches from npm gets the
// release from.
type registryChoice struct {
	// Version is the release to install: the one asked, or, where the
	// installer takes one and only an older one is to be had, that.
	Version string
	// Env has npm take the official registry in place of the one in use.
	Env []string
	// Note says what was chosen and why, for the operation's log.
	Note string
}

// chooseRegistry is where pkg's version, the release of tag (such as
// "latest" or "stable"), is installed from when the npm in use asks
// inUse, a mirror that may lag npm's own registry by hours: the mirror
// while it has the release, else the official registry if it answers,
// else, where the installer takes a version (pinnable), the mirror's
// release of tag if it is newer than installed. A version that is no
// release, the tag itself when the newest was not learned, is the
// mirror's release of tag. It fails with "unavailable" when none will do.
func chooseRegistry(ctx context.Context, ask registryAsker, inUse, pkg, tag, version, installed string, pinnable bool) (registryChoice, error) {
	choice := registryChoice{Version: version}
	if inUse == "" || agentcatalog.Official(inUse) {
		return choice, nil
	}
	mirror := hostOf(inUse)
	if _, ok := agentcatalog.ParseVersionString(version); !ok {
		// npm's own registry was not asked, or did not answer.
		latest, err := ask.RegistryTag(ctx, inUse, pkg, tag)
		if err != nil {
			return choice, nil
		}
		if installed != "" && !releaseNewer(installed, latest) {
			return choice, unavailable(fmt.Sprintf("%s, the npm registry in use, has nothing newer than %s %s, and npm's own registry could not be asked", mirror, pkg, installed))
		}
		choice.Version = latest
		return choice, nil
	}
	err := ask.HasRelease(ctx, inUse, pkg, version)
	if !errors.Is(err, agentcatalog.ErrNoRelease) {
		// It has it, or would not say, as one that wants a login does:
		// npm says what it says then.
		return choice, nil
	}
	official := ask.HasRelease(ctx, agentcatalog.OfficialRegistry, pkg, version)
	if official == nil {
		choice.Env = []string{"npm_config_registry=" + agentcatalog.OfficialRegistry}
		choice.Note = fmt.Sprintf("%s, the npm registry in use, does not have %s %s yet; installing it from registry.npmjs.org", mirror, pkg, version)
		return choice, nil
	}
	lag := fmt.Sprintf("%s, the npm registry in use, does not have %s %s yet, and registry.npmjs.org could not be asked (%v)", mirror, pkg, version, official)
	if !pinnable {
		return choice, unavailable(lag + "; try again once the mirror has it")
	}
	latest, err := ask.RegistryTag(ctx, inUse, pkg, tag)
	if err != nil || (installed != "" && !releaseNewer(installed, latest)) {
		return choice, unavailable(lag + "; try again once the mirror has it")
	}
	choice.Version = latest
	choice.Note = lag + "; installing " + latest + ", its " + tag + " release"
	return choice, nil
}

func releaseNewer(installed, latest string) bool {
	n := agentcatalog.Newer(installed, latest)
	return n != nil && *n
}

func hostOf(registry string) string {
	if u, err := url.Parse(registry); err == nil && u.Host != "" {
		return u.Host
	}
	return registry
}

func unavailable(msg string) error { return &agentops.Failure{Code: "unavailable", Message: msg} }

// mirroredChecker is check, which asks npm's own registry, falling back
// for an npm source it could not ask to the registry the npm in use
// asks, inUse, a mirror that may lag it: in places npm's own does not
// answer from, the mirror's newest is offered rather than none, with
// why.
func mirroredChecker(check releaseChecker, ask registryAsker, inUse func(context.Context) string) releaseChecker {
	return func(ctx context.Context, src agentcatalog.Source, installed string) *apppb.AgentLatest {
		l := check(ctx, src, installed)
		pkg := src.NPMPackage()
		if l.GetVersion() != "" || pkg == "" || ctx.Err() != nil {
			return l
		}
		reg := inUse(ctx)
		if reg == "" || agentcatalog.Official(reg) {
			return l
		}
		tag := src.Channel
		if tag == "" {
			tag = "latest"
		}
		v, err := ask.RegistryTag(ctx, reg, pkg, tag)
		if err != nil {
			l.Problem += "; " + hostOf(reg) + ", the npm registry in use, could not be asked either: " + err.Error()
			return l
		}
		return &apppb.AgentLatest{
			Version: v, Newer: agentcatalog.Newer(installed, v), CheckedMs: l.GetCheckedMs(),
			Problem: l.GetProblem() + "; this is the newest at " + hostOf(reg) + ", the npm registry in use, which can lag it",
		}
	}
}
