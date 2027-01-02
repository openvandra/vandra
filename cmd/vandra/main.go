// Command vandra runs a Vandra Node.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/node"
	"github.com/openvandra/vandra/internal/webui"
)

const usage = `usage:
  vandra relay [--listen :8443] [--tls-cert FILE --tls-key FILE] [--network HEX] [--key-file FILE]
               [--page URL] [--client-ip-header NAME]
  vandra exit [flags]                 run a standalone Exit
  vandra exit offer [--dir DIR] --for LABEL --entry AGENT[:PROVIDER] ... [--days N | --no-expiry]
  vandra exit expiry [--dir DIR] [--days N | --no-expiry] <label|id>
                                     offer and expiry default to 30 days from now
                                     (1 to 366 days). New web offers default to 7 days.
  vandra exit grants [--dir DIR] [--json] [--id HEX]
                                     list grants or select one by its full 32-digit hex id
  vandra exit status [--dir DIR] [--json]
                                     show engines and cache use across all grants
  vandra exit revoke [--dir DIR] <label|id>
  vandra exit signin <claude|codex>
  vandra exits [--dir DIR]            list the Exits this Network borrows
  vandra exits add [--dir DIR] [--address IP:PORT ...] <offer code or ->
                                     add an Exit from a lender's offer code, read from
                                     standard input for -; --address is a local address
                                     it may be dialled at
  vandra exits remove [--dir DIR] <id prefix>
                                     remove a borrowed Exit
  vandra node [flags]                 run a Node; an interrupt stops it and its
                                     turns, SIGTERM leaves the turns running
                                     for the next start to follow
  vandra join [--dir DIR] [--name NAME] [--force] [<invite link or HTTPS Node address>]
                                     join another Node, by default one found
                                     on the local network
  vandra discover [--json] [--wait DURATION]
                                     list Nodes on the local network
  vandra licenses                     print the Vandra license and third-party notices
  vandra update [flags]               check or install signed Node updates
  vandra nodes [--dir DIR]            list owner Nodes
  vandra nodes remove [--dir DIR] <key prefix>
                                     remove an owner Node
  vandra netcheck [--dir DIR] [--json]
                                     show how peers beyond the running Node's NAT reach it
  vandra pair [--dir DIR]             print a link that pairs a browser with the running Node
  vandra pair allow|deny [--dir DIR] <code>
                                     answer a waiting device
  vandra app-key [--dir DIR]          print the device key used by the macOS app
  vandra health [--dir DIR] [--json]  check whether a Node is running and who started it
  vandra devices [--dir DIR]          list paired devices
  vandra devices revoke [--dir DIR] <key prefix>
                                     revoke a paired device and close its connections
  vandra devices revoke [--dir DIR] --plugin <id>
                                     revoke all devices admitted by this plugin
  vandra endpoint add|remove <url> | list [--dir DIR]
                                     manage addresses other Nodes can reach
  vandra relays [--dir DIR]           list the Network's relays
  vandra relays add|remove [--dir DIR] <url>
                                     change the Network's relays, as Settings does
  vandra relays allow|disallow [--dir DIR] <url> <network>
                                     change which other Networks may use this relay
  vandra bridges [--dir DIR]           list the bridges this Node's agents can use
  vandra bridges add [--dir DIR] <node> <agent> [<provider id>]
                                     let this Node's agents use <agent> on <node>, with its own
                                     sign-in or that Node's provider
  vandra providers [--dir DIR]        list this Node's providers
  vandra providers pools [list]
  vandra providers pools set --pool NAME --agent ID --members ID,own,... [--policy ordered|remaining]
  vandra providers pools bind --session ID --pool NAME [--model ID]
                                     use only the current provider and own sign-in
                                     unbind all sessions before adding destinations
  vandra providers pools unbind --session ID
  vandra providers pools remove --pool NAME
  vandra providers status [--pool NAME]
  vandra providers add [--dir DIR] [--catalog ID [--site S] [--region R] |
                     --url URL [--mode M] [--base D=URL ...] [--no-key]] --dialects D,...
                     [--models M,...] [--account] <name>
                                     add a catalogued provider, a relay, or a Claude
                                     account; read the key or token from standard input unless --no-key
  vandra providers add --agent ID [--no-login] [--dir DIR] <name>
                                     add a local agent account and sign in unless --no-login
  vandra providers login [--dir DIR] <id|name>
                                     sign in or re-sign in to a local agent account
  vandra providers rename [--dir DIR] <id|name> <new-name>
                                     rename a local agent account
  vandra providers remove [--dir DIR] <id|name>
                                     remove a local agent account from this Node
  vandra providers use [--dir DIR] [--model ID] [--effort ID] (--default <session> | <session> <id|name|default>)
                                     switch a session to another local agent account or default sign-in
  vandra session list|new|send|read|cancel|archive [--dir DIR] ...
                                     work with conversations on this machine's Node;
                                     vandra session --help shows flags and exit codes
  vandra requests [list|show|answer] [--dir DIR] ...
                                     inspect and answer pending approvals and questions
  vandra session-parent [--node URL] SESSION PARENT_URI|root
  vandra translate [--dir DIR] [--provider ID --model ID --mine LANG --ai LANG] on|off|show SESSION
  vandra compact [--priority normal|urgent] [--instructions TEXT] SESSION
  vandra compact-policy [--session SESSION] [on|off|inherit | --threshold TOKENS|off|inherit | --page N]
  vandra call [--dir DIR] [--op OP] <method or collection> ['<json>' | -]
                                     call a device query or command on this machine's Node
                                     or read a collection. Use api.catalogue to list methods.
                                     A command sent again with the same --op runs once.
  vandra prompts [--dir DIR]          list what agents offer you, on this machine's Node only
  vandra prompts answer [--dir DIR] [--op OP] <id> open|dismiss
                                     answer a prompt; open prints the link. Without --op one
                                     is drawn and printed first, to send it again with.
  vandra tokens list [--dir DIR]      list token metadata on this machine's Node
  vandra tokens create [--dir DIR] --name N [--level read|message|control]
                     [--scope network|node|project=DIR|session=ID] [--expires 720h]
                                     print a new token once (default: node, read, 30 days)
  vandra tokens revoke [--dir DIR] <id>
  vandra plugin list|info|stats|enable|disable|grant|revoke|restart|retry [--dir DIR] ...
                                     manage the Network's plugins from this machine's Node;
                                     vandra plugin alone shows each command's flags
  vandra plugin check [flags] <command> [args]
                                     try an agent plugin you are writing, with no Node
  vandra api [--node URL] <method> ['<json>' | -]
                                     - reads one JSON object from standard input (up to 1 MiB)
                                     call a Node's HTTP API with VANDRA_TOKEN; events reads its events
  vandra mcp [--node URL]             serve the token's methods as MCP tools on standard input and output
  vandra service install [flags]      run the Node at login, with the node flags
  vandra service start|stop|repair|status|uninstall [flags]`

var diagnostics = os.Stderr

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	// Only an Exit and the plugins it runs handle others' turns; a Node's
	// own plugins log as before.
	exitPlugin := os.Args[1] == pluginCommand && len(os.Args) > 2 && (os.Args[2] == "exit" || os.Args[2] == "exit-personal")
	private := exitPlugin || (os.Args[1] == "exit" && (len(os.Args) == 2 || strings.HasPrefix(os.Args[2], "-")))
	if private {
		if privateProcess(os.Args[1] == "exit") != nil {
			fmt.Fprintln(os.Stderr, "private process setup failed")
			os.Exit(1)
		}
		diagnostics = diagnosticSink()
		defer func() {
			if recover() != nil {
				_, _ = fmt.Fprintln(diagnostics, "panic: internal failure")
				os.Exit(1)
			}
		}()
	}
	dropCredentials(os.Args[1])
	var err error
	switch os.Args[1] {
	case "text-plugin":
		err = serveTranslator()
	case "translate":
		err = runTranslation(os.Args[2:], os.Stdout)
	case "session":
		err = runSession(os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "requests":
		err = runRequests(os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "session-parent":
		err = runSessionParent(os.Args[2:], os.Stdout)
	case "compact", "compact-policy":
		err = runCompact(os.Args[1], os.Args[2:], os.Stdout)
	case "call":
		err = runCall(os.Args[2:], os.Stdin, os.Stdout)
	case "prompts":
		err = runPrompts(os.Args[2:], os.Stdout, os.Stderr)
	case "tokens":
		err = runTokens(os.Args[2:], os.Stdout)
	case "plugin":
		err = runPlugin(os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "api":
		err = runAPI(os.Args[2:], os.Stdin, os.Stdout)
	case "mcp":
		err = runMCP(os.Args[2:], os.Stdin, os.Stdout)
	case "card-mcp":
		err = app.ServeCardMCP(context.Background(), os.Stdin, os.Stdout)
	case "acp-mcp":
		err = acpagent.BridgeMCP(context.Background(), os.Stdin, os.Stdout)
	case "relay":
		err = runRelay(os.Args[2:])
	case "exit":
		err = runExit(os.Args[2:])
	case "exits":
		err = runExits(os.Args[2:], os.Stdin, os.Stdout)
	case "node":
		err = runNode(os.Args[2:])
	case "join":
		err = runJoin(os.Args[2:])
	case "discover":
		err = runDiscover(os.Args[2:])
	case "licenses":
		err = runLicenses(os.Args[2:], os.Stdout)
	case "update":
		err = runUpdate(os.Args[2:], os.Stdout)
	case "nodes":
		err = runNodes(os.Args[2:])
	case "netcheck":
		err = runNetcheck(os.Args[2:])
	case "pair":
		err = runPair(os.Args[2:])
	case "app-key":
		err = runAppKey(os.Args[2:])
	case "health":
		err = runHealth(os.Args[2:])
	case "devices":
		err = runDevices(os.Args[2:])
	case "endpoint":
		err = runEndpoint(os.Args[2:])
	case "relays":
		err = runRelays(os.Args[2:])
	case "bridges":
		err = runBridges(os.Args[2:])
	case "providers":
		err = runProviders(os.Args[2:])
	case "service":
		err = runService(os.Args[2:])
	case holdCommand:
		err = runHold(os.Args[2:])
	case browserPipeCommand:
		err = runBrowserPipe(os.Args[2:])
	case "admission-plugin":
		err = runAdmissionPlugin(os.Args[2:])
	case node.TrialCommand:
		err = runUpdateTrial(os.Args[2:], os.Stdin, os.Stdout)
	case pluginCommand:
		err = runAgentPlugin(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		if private {
			msg := err.Error()
			if !node.IsListenerFailure(msg) {
				msg = bridge.ParseCause(msg).Class
			}
			_, _ = fmt.Fprintln(diagnostics, "vandra:", msg)
		} else {
			fmt.Fprintln(os.Stderr, "vandra:", err)
		}
		if e, ok := errors.AsType[*exitError](err); ok {
			os.Exit(e.status)
		}
		os.Exit(1)
	}
}

// exitError is an error a command ends with a status of its own for.
type exitError struct {
	status int
	err    error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// maxLog bounds the Node's log file; one older file is kept beside it.
const maxLog = 10 << 20

type nodeOptions struct {
	dir, scratch, listen, agents *string
	networkName                  *string
	httpsListen, tlsCert, tlsKey *string
	lan                          *bool
	lanAPI                       *bool
	exit                         *optionalBool
	relays                       *stringFlags
}

func defaultDir() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return "vandra"
	}
	return filepath.Join(config, "vandra")
}

// defaultScratch is where conversations in no project work: in the home
// folder, where their files are found.
func defaultScratch() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Vandra", "projects")
}

func nodeFlags(fl *flag.FlagSet) nodeOptions {
	exit := new(optionalBool)
	fl.Var(exit, "exit", "participate in Exits (fixed when given)")
	relays := new(stringFlags)
	fl.Var(relays, "relay", "external relay URL to register at (repeatable, fixed when given)")
	return nodeOptions{
		networkName: fl.String("network-name", "", "name to seed an unnamed Network (defaults to the OS account name)"),
		relays:      relays,
		exit:        exit,
		dir:         fl.String("dir", defaultDir(), "directory for the Node's identity and state"),
		scratch:     fl.String("scratch", defaultScratch(), "directory for the conversations in no project, by day"),
		listen:      fl.String("listen", "127.0.0.1:7878", "address to serve on"),
		agents:      fl.String("agents", "claude", "comma-separated agents to offer: claude, codex, pi, agy, fake; or auto, those installed"),
		httpsListen: fl.String("https-listen", "", "additional address to serve over HTTPS, such as :7443"),
		tlsCert:     fl.String("tls-cert", "", "PEM certificate chain for HTTPS"),
		tlsKey:      fl.String("tls-key", "", "PEM private key for HTTPS"),
		lan:         fl.Bool("lan", false, "serve the local network over plain HTTP"),
		lanAPI:      fl.Bool("lan-api", false, "let the API and MCP answer plain HTTP from private and link-local addresses: tokens then travel unencrypted (fixed when given)"),
	}
}

// The hosted Exit starts in its own working directory. Resolve relative
// homes once so both the Node's plugins and the Exit use the same paths.
func nodeExitEnv(signIn app.NativeSignIn) ([]string, error) {
	env := signIn.Env("claude")
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		home := os.Getenv(key)
		if home == "" {
			continue
		}
		if !filepath.IsAbs(home) {
			abs, err := filepath.Abs(home)
			if err != nil {
				return nil, err
			}
			if err := os.Setenv(key, abs); err != nil {
				return nil, err
			}
			home = abs
		}
		env = append(env, key+"="+home)
	}
	return env, nil
}

// sessionLimitFlags leaves a limit at 0 for the Node to size by the
// host's CPU and memory.
func sessionLimitFlags(fl *flag.FlagSet) func() app.SessionLimits {
	maxChildren := fl.Uint("max-session-children", 0, "listed direct children per session (0 sizes by CPU and memory)")
	maxActive := fl.Uint("max-active-sessions", 0, "active sessions on this Node (0 sizes by CPU and memory)")
	return func() app.SessionLimits {
		return app.SessionLimits{MaxChildren: *maxChildren, MaxActive: *maxActive}
	}
}

func runNode(args []string) error {
	plistPath := ""
	if runtime.GOOS == "darwin" {
		plistPath = defaultLaunchdPlistPath()
	}
	isLaunchd := detectLaunchdService(args, os.Getenv, plistPath)
	var guard *launchdGuard
	flagHandling := flag.ExitOnError
	if isLaunchd {
		flagHandling = flag.ContinueOnError
		scanned := scanNodeFlags(args)
		guard = newLaunchdGuard(
			launchdStatePath(args),
			buildVersion(),
			scanned.dir,
			scanned.listen,
		)
	}
	var log *slog.Logger
	reportStop := func(msg string, err error) {
		if log != nil {
			if err != nil {
				log.Error(msg, "err", err)
			} else {
				log.Error(msg)
			}
			return
		}
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "vandra: %s: %v\n", msg, err)
		} else {
			_, _ = fmt.Fprintf(os.Stderr, "vandra: %s\n", msg)
		}
	}
	return runWithLaunchdGuard(guard, reportStop, func() error {
		if err := privateServiceLogs(); err != nil {
			return err
		}
		signIn := app.ClearAgentEnv()
		o, err := parseNode(args, flagHandling)
		if err != nil {
			return err
		}
		dir, witness := *o.dir, *o.witness
		if guard != nil {
			guard.updateMeta(dir, *o.listen)
		}
		var logOut io.Writer = os.Stderr
		if *o.log != "" {
			f, err := openLog(*o.log, maxLog)
			if err != nil {
				return err
			}
			logOut = f
		}
		log = slog.New(slog.NewTextHandler(logOut, nil))
		// The layers log through the default logger: it goes to the same place.
		slog.SetDefault(log)
		// Pin git before any agent can put another on PATH.
		if git, err := app.GitPath(); err != nil {
			log.Warn("git unavailable to the Node", "err", err)
		} else {
			log.Info("git", "path", git)
		}
		ctx, stop := stopContext()
		defer stop(nil)
		exitEnv, err := nodeExitEnv(signIn)
		if err != nil {
			return err
		}
		var manage *app.AgentManagement
		if !witness {
			if manage, err = o.management(signIn); err != nil {
				return err
			}
		}
		webFS := webui.FS()
		if *o.web != "" {
			webFS = os.DirFS(*o.web)
		}
		writeStacksOnSignal(ctx)
		updates := updateConfig(args, *o.tethered, stop)
		if *o.tethered {
			relaunching := make(chan struct{}, 1)
			updates.Relaunching = relaunching
			go func() { stop(tether(os.Stdin, relaunching)) }()
		}
		marker := os.Getenv(serviceMarker)
		if marker == "" && isLaunchd {
			marker = "launchd"
		}
		runner, serviceName := nodeRunner(*o.tethered, marker)
		cfg := node.Config{Exit: o.exit.value, NetworkName: *o.networkName, Relays: o.relayURLs, Dir: dir, Scratch: *o.scratch, Listen: *o.listen, HTTPS: o.https, LAN: *o.lan, LANAPI: *o.lanAPI, LANByDefault: true, ManageAgents: manage, Prices: true, ListModels: true, Web: webFS, Log: log, Built: buildStamp(), Version: buildVersion(), Runner: runner, Service: serviceName, Updates: updates}
		if guard != nil {
			cfg.OnReady = guard.onReady
		}
		if exe, e := os.Executable(); e == nil && !witness {
			processor := bundledTranslator(exe)
			defer processor.Close()
			cfg.ProcessText = processor.Process
		}
		cfg.ExitEnv = exitEnv
		if witness {
			off := false
			cfg.Witness, cfg.Exit, cfg.Prices, cfg.ListModels = true, &off, false, false
		}
		cfg.SessionLimits = o.sessionLimits()
		cfg.PairingTrustedHosts = os.Getenv("VANDRA_PAIRING_TRUSTED_HOSTS")
		if *o.invite {
			cfg.Out = os.Stdout
		}
		if cfg.Holder, err = holder(); err != nil {
			return err
		}
		if cfg.BrowserPipe, err = browserPipe(); err != nil {
			return err
		}
		cfg.RouterPlugins, cfg.AdmissionPlugins = o.routerPlugins, o.admissionPlugins
		if !witness {
			cfg.ProviderPlugin = o.providerPlugin
		}
		return updatedExit(ctx, node.Run(ctx, cfg))
	})
}
