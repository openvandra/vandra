package agentcatalog

import "github.com/openvandra/vandra/internal/apppb"

const (
	native   = apppb.InstallMethod_INSTALL_METHOD_NATIVE
	npm      = apppb.InstallMethod_INSTALL_METHOD_NPM
	homebrew = apppb.InstallMethod_INSTALL_METHOD_HOMEBREW
	bun      = apppb.InstallMethod_INSTALL_METHOD_BUN
)

var (
	unix    = []string{"darwin", "linux"}
	windows = []string{"windows"}
)

// The argv of each method. An npm update always names the prefix of the
// installation it updates, so it replaces that one and not whatever the
// npm on the search path would choose; an install names one only for a
// user prefix.
var (
	npmInstall  = []string{"npm", "install", "--global", "{package}@{version}"}
	npmUpdate   = []string{"npm", "install", "--global", "--prefix", "{prefix}", "{package}@{version}"}
	npmPrefix   = []string{"--prefix", "{prefix}"}
	bunInstall  = []string{"bun", "install", "--global", "{package}@{version}"}
	brewInstall = []string{"brew", "install", "--cask", "{package}"}
	brewUpdate  = []string{"brew", "upgrade", "--cask", "{package}"}
	// The vendors' shell installers, downloaded over https and run as
	// files without elevation; neither elevates by itself.
	shScript = []string{"bash", "{script}"}
	psScript = []string{"powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "{script}"}
	// A native program asked to update itself: the installation's own,
	// which it replaces. Vandra runs agents non-interactively, which
	// never updates them in the background.
	selfUpdate = []string{"{program}", "update"}
)

// recipes is the shipped catalog. Each method is one its vendor documents.
var recipes = []Recipe{
	{
		ID: "claude", Name: "Claude Code", Plugin: "claude", Automatic: true,
		Homepage: "https://code.claude.com/docs/en/setup",
		Names:    []string{"claude"},
		Version:  []string{"--version"},
		Methods: []Method{
			// The native installer puts it in ~/.local/bin; "claude update"
			// updates it, following its release channel.
			{
				Method: native, Platforms: unix,
				Script: "https://claude.ai/install.sh", ScriptHosts: claudeHosts,
				Install: with(shScript, "{version}"), Update: selfUpdate,
				Latest: claudeLatest, Channels: claudeChannels,
			},
			{
				Method: native, Platforms: windows,
				Script: "https://claude.ai/install.ps1", ScriptHosts: claudeHosts,
				Install: with(psScript, "{version}"), Update: selfUpdate,
				Latest: claudeLatest, Channels: claudeChannels,
			},
			withChannels(npmMethod("@anthropic-ai/claude-code", unix, "~/.local", needNPM)),
			withChannels(npmMethod("@anthropic-ai/claude-code", windows, "", needNPM)),
			// The "claude-code" cask follows the stable channel, whatever
			// the settings say; "claude-code@latest" is another package.
			brewMethod("claude-code"),
		},
	},
	{
		ID: "codex", Name: "Codex", Plugin: "codex", Automatic: true,
		Homepage: "https://developers.openai.com/codex/cli",
		Names:    []string{"codex"},
		Version:  []string{"--version"},
		Methods: []Method{
			// The standalone installer keeps its releases under
			// $CODEX_HOME/packages/standalone and links the program into
			// ~/.local/bin (%LOCALAPPDATA%\Programs\OpenAI\Codex\bin on
			// Windows); "codex update" runs it again.
			{
				Method: native, Platforms: unix,
				Script: "https://chatgpt.com/codex/install.sh", ScriptHosts: codexHosts,
				Install: shScript, Update: selfUpdate, Env: codexQuiet,
				Latest: codexLatest,
			},
			{
				Method: native, Platforms: windows,
				Script: "https://chatgpt.com/codex/install.ps1", ScriptHosts: codexHosts,
				Install: psScript, Update: selfUpdate, Env: codexQuiet,
				Latest: codexLatest,
			},
			npmMethod("@openai/codex", unix, "~/.local", codexNode, needNPM),
			npmMethod("@openai/codex", windows, "", codexNode, needNPM),
			brewMethod("codex"),
		},
	},
	{
		ID: "pi", Name: "pi", Plugin: "pi", Automatic: true,
		Homepage: "https://pi.dev",
		Names:    []string{"pi"},
		Version:  []string{"--version"},
		Methods: []Method{
			// The vendor documents installing it without lifecycle
			// scripts, which it does not need. An installation of its
			// former package, @mariozechner/pi-coding-agent, is not
			// updated by this one: it needs installing again.
			ignoreScripts(npmMethod("@earendil-works/pi-coding-agent", unix, "~/.local", piNode, needNPM)),
			ignoreScripts(npmMethod("@earendil-works/pi-coding-agent", windows, "", piNode, needNPM)),
			// Its installer's managed install, on macOS and Linux only,
			// keeps pinned releases under ~/.pi/agent/install behind the
			// launcher ~/.pi/agent/bin/pi; "pi update" updates it, with
			// "npm ci" from the registry the user's npm uses. Without a
			// terminal the installer asks nothing, but would ask to install
			// Node.js, so it needs one already.
			{
				Method: native, Platforms: unix,
				Script: "https://pi.dev/install.sh", ScriptHosts: piHosts,
				Install: shScript, Update: selfUpdate,
				Requires: []Requirement{piNode, needNPM}, Registry: "@earendil-works/pi-coding-agent",
				Latest: piLatest,
			},
		},
	},
	{
		ID: "agy", Name: "Antigravity CLI", Plugin: "agy", Automatic: true,
		Homepage: "https://antigravity.google/docs/getting-started",
		Names:    []string{"agy"},
		Version:  []string{"--version"},
		Methods: []Method{
			// Its installer installs the newest release into the user's
			// home and leaves one already installed alone; "agy update"
			// updates it.
			{
				Method: native, Platforms: unix,
				Script: "https://antigravity.google/cli/install.sh", ScriptHosts: agyHosts,
				Install: shScript, Update: selfUpdate,
				Latest: agyManifest,
			},
			{
				Method: native, Platforms: windows,
				Script: "https://antigravity.google/cli/install.ps1", ScriptHosts: agyHosts,
				Install: psScript, Update: selfUpdate,
				Latest: agyManifest,
			},
		},
	},
	{
		ID: "agy-acp", Name: "Antigravity", Plugin: "agy-acp", LocateOnly: true, Automatic: true,
		Homepage: "https://antigravity.google/docs/getting-started",
		Names:    []string{"agy"},
		Version:  []string{"--version"},
		Methods: []Method{
			// Its installer installs the newest release into the user's
			// home and leaves one already installed alone; "agy update"
			// updates it.
			{
				Method: native, Platforms: unix,
				Script: "https://antigravity.google/cli/install.sh", ScriptHosts: agyHosts,
				Install: shScript, Update: selfUpdate,
				Latest: agyManifest,
			},
			{
				Method: native, Platforms: windows,
				Script: "https://antigravity.google/cli/install.ps1", ScriptHosts: agyHosts,
				Install: psScript, Update: selfUpdate,
				Latest: agyManifest,
			},
		},
	},
	{
		ID: "omp", Name: "Oh My Pi", Plugin: "omp", Automatic: true,
		Homepage: "https://github.com/can1357/oh-my-pi",
		Names:    []string{"omp"},
		Version:  []string{"--version"},
		Methods: []Method{
			// The native installer downloads a pinned prebuilt binary into
			// ~/.local/bin (or %LOCALAPPDATA%\omp on Windows) and atomically
			// replaces any existing binary, so the same command installs and
			// updates it.
			{
				Method: native, Platforms: unix,
				Script: "https://omp.sh/install", ScriptHosts: ompHosts,
				Install: ompUnixNative, Update: ompUnixNative,
				VersionArgs: ompUnixVersion,
				Latest:      ompLatest,
			},
			{
				Method: native, Platforms: windows,
				Script: "https://omp.sh/install.ps1", ScriptHosts: ompHosts,
				Install: ompWinNative, Update: ompWinNative,
				VersionArgs: ompWinVersion,
				Latest:      ompLatest,
			},
			bunMethod("@oh-my-pi/pi-coding-agent", ompBun),
		},
	},
}

var (
	needNPM = Requirement{Program: "npm"}
	// The packages' "engines".
	codexNode = Requirement{Program: "node", Min: "16.0.0"}
	piNode    = Requirement{Program: "node", Min: "22.19.0"}
	ompBun    = Requirement{Program: "bun", Min: "1.4.4"}

	piHosts = []string{"pi.dev"}
	// The release pi.dev/install.sh installs; public, asked without
	// credentials.
	piLatest = Source{Kind: SourceManifest, URL: "https://pi.dev/api/installer/releases/latest"}

	claudeHosts = []string{"claude.ai", "downloads.claude.ai"}
	// The version file claude.ai/install.sh reads at line 149 (its base
	// at line 38), as claude.ai/install.ps1 does at line 30 (base at line
	// 17); public, asked without credentials.
	claudeLatest = Source{Kind: SourceManifest, URL: "https://downloads.claude.ai/claude-code-releases/latest"}
	// The installers read no file for the stable channel; npm publishes
	// it as the package's "stable" dist-tag.
	claudeChannels = map[string]Source{
		"latest": claudeLatest,
		"stable": {Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/@anthropic-ai/claude-code/dist-tags", Channel: "stable"},
	}

	// chatgpt.com/codex/install.sh and install.ps1 redirect (302) to
	// releases.openai.com/codex/; its "latest" channel publishes the
	// version the package's "latest" dist-tag does.
	codexHosts  = []string{"chatgpt.com", "releases.openai.com"}
	codexLatest = Source{Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/@openai/codex/dist-tags", Channel: "latest"}
	// Without it the installer may ask on the terminal whether to start
	// Codex once installed.
	codexQuiet = []string{"CODEX_NON_INTERACTIVE=1"}

	agyHosts = []string{"antigravity.google"}
	// The manifest antigravity.google/cli/install.sh reads at line 102
	// (its base at line 11), as install.ps1 does at line 65 (base at line
	// 21); public, asked without credentials.
	agyManifest = Source{
		Kind: SourceManifest,
		URL:  "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/{platform}.json",
		// The names its installers use; they pick a musl build on such
		// Linux, which publishes the same versions.
		Platforms: map[string]string{
			"darwin/amd64": "darwin_amd64", "darwin/arm64": "darwin_arm64",
			"linux/amd64": "linux_amd64", "linux/arm64": "linux_arm64",
			"windows/amd64": "windows_amd64", "windows/arm64": "windows_arm64",
		},
	}

	// https://omp.sh/install and https://omp.sh/install.ps1 both redirect
	// (302) to raw.githubusercontent.com/can1357/oh-my-pi/main/scripts/.
	ompHosts       = []string{"omp.sh", "raw.githubusercontent.com"}
	ompUnixNative  = with(shScript, "--binary")
	ompUnixVersion = []string{"--ref", "v{version}"}
	ompWinNative   = with(psScript, "-Binary")
	ompWinVersion  = []string{"-Ref", "v{version}"}
	ompLatest      = Source{Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/@oh-my-pi/pi-coding-agent/dist-tags", Channel: "latest"}
)

// npmMethod installs a package globally with npm. On Windows npm's global
// prefix is already the user's, so there is no other to offer.
func npmMethod(pkg string, platforms []string, userPrefix string, requires ...Requirement) Method {
	m := Method{
		Method: npm, Platforms: platforms, Package: pkg, Requires: requires,
		Install: npmInstall, Update: npmUpdate, Registry: pkg,
		Latest: Source{Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/" + pkg + "/dist-tags", Channel: "latest"},
	}
	if userPrefix != "" {
		m.UserPrefix, m.PrefixArgs = userPrefix, npmPrefix
	}
	return m
}

// withChannels has an npm method's newest release follow the release
// channel of the installation, as the package's dist-tag of its name.
func withChannels(m Method) Method {
	m.Channels = map[string]Source{}
	for _, name := range []string{"latest", "stable"} {
		src := m.Latest
		src.Channel = name
		m.Channels[name] = src
	}
	return m
}

func ignoreScripts(m Method) Method {
	m.Install = with(m.Install[:3], with([]string{"--ignore-scripts"}, m.Install[3:]...)...)
	m.Update = with(m.Update[:3], with([]string{"--ignore-scripts"}, m.Update[3:]...)...)
	return m
}

// with is base followed by more, sharing nothing with base.
func with(base []string, more ...string) []string {
	return append(append(make([]string, 0, len(base)+len(more)), base...), more...)
}

func brewMethod(cask string) Method {
	return Method{
		Method: homebrew, Platforms: unix, Package: cask, Requires: []Requirement{{Program: "brew"}},
		Install: brewInstall, Update: brewUpdate,
		Latest: Source{Kind: SourceHomebrew, URL: "https://formulae.brew.sh/api/cask/" + cask + ".json"},
	}
}

// bunMethod installs a package globally with bun on Unix. On Windows,
// bun writes standalone .exe shims whose package cannot be resolved from
// the binary path, so Windows uses the native installer instead.
func bunMethod(pkg string, requires ...Requirement) Method {
	return Method{
		Method: bun, Platforms: unix, Package: pkg, Requires: requires,
		Install: bunInstall, Update: bunInstall,
		Latest: Source{Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/" + pkg + "/dist-tags", Channel: "latest"},
	}
}

// For is the catalog on goos: every recipe, with only the methods that
// work there.
func For(goos string) []Recipe {
	out := make([]Recipe, 0, len(recipes))
	for _, r := range recipes {
		var ms []Method
		for _, m := range r.Methods {
			if m.On(goos) {
				ms = append(ms, m)
			}
		}
		r.Methods = ms
		out = append(out, r)
	}
	return out
}

// Lookup is the recipe with id on goos.
func Lookup(goos, id string) (Recipe, bool) {
	for _, r := range For(goos) {
		if r.ID == id {
			return r, true
		}
	}
	return Recipe{}, false
}

// On says whether m works on goos.
func (m Method) On(goos string) bool {
	if len(m.Platforms) == 0 {
		return true
	}
	for _, p := range m.Platforms {
		if p == goos {
			return true
		}
	}
	return false
}

// Proto is r as published in "agent-catalog".
func (r Recipe) Proto() *apppb.AgentRecipe {
	p := &apppb.AgentRecipe{Id: r.ID, Name: r.Name, Homepage: r.Homepage}
	for _, m := range r.Methods {
		am := &apppb.AgentMethod{Method: m.Method, Package: m.Package, UserPrefix: m.UserPrefix != ""}
		for _, q := range m.Requires {
			am.Requires = append(am.Requires, q.Program)
		}
		p.Methods = append(p.Methods, am)
	}
	return p
}
