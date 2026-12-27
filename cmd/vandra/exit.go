package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/node"
)

func defaultExitDir() string { return filepath.Join(defaultDir(), "exit") }

func runExit(args []string) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return runExitCommand(args[0], args[1:])
	}
	fl := flag.NewFlagSet("exit", flag.ContinueOnError)
	// These are the Node's transport flags and validation, without its session,
	// agent discovery, admission, browser or update options.
	opts := nodeOptions{dir: fl.String("dir", defaultExitDir(), "directory for the Exit's identity and grants"), listen: fl.String("listen", "127.0.0.1:7879", "address to serve on"), lan: fl.Bool("lan", false, "serve the local network over plain HTTP"), httpsListen: fl.String("https-listen", "", "additional HTTPS address"), tlsCert: fl.String("tls-cert", "", "PEM certificate chain"), tlsKey: fl.String("tls-key", "", "PEM private key"), relays: new(stringFlags)}
	fl.Var(opts.relays, "relay", "relay registration URL (repeatable)")
	legacy := fl.Bool("legacy-migrate", false, "quarantine legacy Claude runs for recovery and delete quarantined sources after 24 hours")
	ramDir := fl.String("ram-dir", "", "private tmpfs for engine state on Linux")
	name := fl.String("name", "", "name borrowers see the Exit by (default: this machine's name)")
	hideErrors := fl.Bool("hide-engine-errors", false, "tell borrowers a failure only in the Exit's own words, not its engine's")
	personal := fl.Bool("node-hosted", false, "use personal agent homes for Node lending")
	tethered := fl.Bool("stdin-tether", false, "stop when the supervising Node exits")
	providers := fl.String("providers", "", "JSON file of endpoint provider descriptors; secrets stay in the named files")
	logPath := fl.String("log", "", "write the log to this file, kept to a bounded size, instead of stderr")
	if err := fl.Parse(args); err != nil {
		return err
	}
	home := os.Getenv("CODEX_HOME")
	signIn := app.ClearAgentEnv()
	var out io.Writer = diagnostics
	if *logPath != "" {
		f, err := openLog(*logPath, maxLog)
		if err != nil {
			return err
		}
		out = f
	}
	slog.SetDefault(slog.New(bridge.FilterDiagnostics(slog.NewTextHandler(out, nil))))
	if runtime.GOOS == "windows" && !*personal {
		return errors.New("standalone Exit hosting is not supported on Windows")
	}
	if fl.NArg() != 0 {
		return errors.New("usage: vandra exit [transport flags]")
	}
	https, err := opts.httpsConfig()
	if err != nil {
		return node.ErrExitTLS
	}
	relays, err := opts.relayConfig()
	if err != nil {
		return err
	}
	exitDir, err := filepath.Abs(*opts.dir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(exitDir, 0o700); err != nil {
		return err
	}
	ctx, stop := stopContext()
	defer stop(nil)
	if *tethered {
		go func() { stop(tether(os.Stdin, nil)) }()
	}
	return node.RunExit(ctx, node.ExitConfig{Dir: exitDir, Name: *name, HideEngineErrors: *hideErrors, Listen: *opts.listen, LAN: *opts.lan, NodeHosted: *personal, HTTPS: https, Relays: relays, Log: slog.Default(), Start: func(ctx context.Context) (node.ExitServices, error) {
		engines, err := openExitEngines(ctx, exitDir, *providers, *personal, signIn, home, *ramDir, *legacy)
		if err != nil {
			return node.ExitServices{}, err
		}
		go engines.refreshLoop(ctx)
		return node.ExitServices{Server: engines.server(), Status: engines.status, Close: engines.close, Policy: engines.setPolicy, Reload: func() error { return engines.reload(*providers) }}, nil
	}})
}

func runExitCommand(command string, args []string) error {
	if command == "grants" || command == "status" {
		return runExitReport(command, args, os.Stdout)
	}
	if command == "signin" {
		if len(args) != 1 {
			return errors.New("usage: vandra exit signin <claude|codex>")
		}
		return exitSignIn(args[0], os.Stdin, os.Stdout, os.Stderr)
	}
	fl := flag.NewFlagSet("exit "+command, flag.ContinueOnError)
	dir := fl.String("dir", defaultExitDir(), "directory of the running Exit")
	label := fl.String("for", "", "grant label")
	entries := new(stringFlags)
	fl.Var(entries, "entry", "agent[:provider] to lend (repeatable)")
	days := fl.Int("days", 30, "days from now, 1 to 366 (new web offers default to 7 days)")
	never := fl.Bool("no-expiry", false, "the grant does not end until revoked")
	if err := fl.Parse(args); err != nil {
		return err
	}
	q := node.ExitRequest{Command: command, Label: *label, Days: *days, NoExpiry: *never}
	switch command {
	case "offer":
		if fl.NArg() != 0 {
			return errors.New("usage: vandra exit offer --for LABEL --entry AGENT[:PROVIDER] [--days N | --no-expiry]")
		}
		for _, entry := range *entries {
			agent, provider, _ := strings.Cut(entry, ":")
			q.Entries = append(q.Entries, &apppb.ExitEntry{Agent: agent, Provider: provider})
		}
	case "expiry":
		if fl.NArg() != 1 {
			return errors.New("usage: vandra exit expiry [--dir DIR] [--days N | --no-expiry] <label|id>")
		}
		q.Label = fl.Arg(0)
	case "revoke":
		if fl.NArg() != 1 {
			return errors.New("usage: vandra exit revoke [--dir DIR] <label|id>")
		}
		q.Label = fl.Arg(0)
	default:
		return errors.New("usage: vandra exit [offer|grants|expiry|revoke|signin|status]")
	}
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	answer, err := node.AskExit(*dir, string(b))
	if err != nil {
		return err
	}
	fmt.Println(answer)
	return nil
}

// Sign-in is the native interactive CLI attached directly to the terminal.
// Vandra neither captures its output nor opens any agent credential file.
func exitSignIn(agent string, in *os.File, out, errOut *os.File) error {
	if agent == "codex" {
		if _, err := exitCodexHome(); err != nil {
			return err
		}
	}
	argv, err := exitSignInArgs(agent)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = app.CleanAgentEnv(os.Environ())
	if agent == "codex" {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+os.Getenv("CODEX_HOME"))
	}
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	return cmd.Run()
}
func exitSignInArgs(agent string) ([]string, error) {
	switch agent {
	case "claude":
		return []string{"claude", "auth", "login"}, nil
	case "codex":
		return []string{"codex", "login", "--device-auth"}, nil
	}
	return nil, errors.New("exit sign-in supports claude and codex")
}
