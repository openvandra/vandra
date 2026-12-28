package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
)

// serviceBackend is the service manager that runs the Node: launchd, systemd
// or Windows Task Scheduler.
type serviceBackend interface {
	install() error
	uninstall() error
	status() (string, error)
	start() (string, error)
	stop() (string, error)
	repair() (string, error)
	installHint() string
}

// service is how the Node runs at login, as the user.
type service struct {
	exe     string   // the vandra binary
	args    []string // its arguments
	env     [][2]string
	logs    string // directory for the Node's logs
	command func(name string, args ...string) ([]byte, error)
	backend serviceBackend
}

func newService() (*service, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return nil, errors.New("vandra service is unsupported on this platform; supported on macOS (launchd), Linux (systemd) and Windows (Task Scheduler)")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil, err
	}
	s := &service{
		exe: exe,
		command: func(name string, args ...string) ([]byte, error) {
			return exec.Command(name, args...).CombinedOutput()
		},
	}
	switch runtime.GOOS {
	case "darwin":
		s.backend = newLaunchdService(s, home)
	case "linux":
		s.backend = newSystemdService(s, home, os.Getenv)
	case "windows":
		s.backend = newSchtasksService(s, home, os.Getenv)
	}
	return s, nil
}

// serviceEnv is what the job's environment keeps from the one installing
// it: launchd and systemd's user manager give a bare PATH, which finds
// neither claude nor codex.
func serviceEnv(getenv func(string) string) [][2]string {
	var env [][2]string
	for _, k := range []string{"PATH", "HOME"} {
		if v := getenv(k); v != "" {
			env = append(env, [2]string{k, v})
		}
	}
	return env
}

func runService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: vandra service install|uninstall|status|start|stop|repair [flags]")
	}
	// What the scheduled task runs: the Node, kept running.
	if args[0] == "run" {
		return runSupervised(args[1:])
	}
	s, err := newService()
	if err != nil {
		return err
	}
	return runServiceWith(s, args, os.Stdout)
}

func runServiceWith(s *service, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vandra service install|uninstall|status|start|stop|repair [flags]")
	}
	switch args[0] {
	case "install":
		fl := flag.NewFlagSet("service install", flag.ExitOnError)
		node := nodeFlags(fl)
		_ = fl.Parse(args[1:])
		if err := s.configureNode(node); err != nil {
			return err
		}
		s.env = serviceEnv(os.Getenv)
		if err := s.backend.install(); err != nil {
			return err
		}
		_, _ = fmt.Fprint(stdout, s.installMessage(node))
		return nil
	case "uninstall":
		return s.backend.uninstall()
	case "status":
		if l, ok := s.backend.(*launchdService); ok {
			fl := flag.NewFlagSet("service status", flag.ExitOnError)
			dir := fl.String("dir", "", "expected directory of the Node service")
			asJSON := fl.Bool("json", false, "print status as JSON")
			_ = fl.Parse(args[1:])
			if *dir != "" {
				abs, err := filepath.Abs(*dir)
				if err != nil {
					return err
				}
				l.expectedDir = abs
			}
			l.asJSON = *asJSON
		}
		out, err := s.backend.status()
		_, _ = fmt.Fprintln(stdout, out)
		return err
	case "start", "stop", "repair":
		if l, ok := s.backend.(*launchdService); ok {
			if err := parseLaunchdActionFlags(l, args[0], args[1:]); err != nil {
				return err
			}
		}
		var out string
		var err error
		switch args[0] {
		case "start":
			out, err = s.backend.start()
		case "stop":
			out, err = s.backend.stop()
		case "repair":
			out, err = s.backend.repair()
		}
		if out != "" {
			_, _ = fmt.Fprintln(stdout, out)
		}
		return err
	}
	return fmt.Errorf("unknown service command %q", args[0])
}

func parseLaunchdActionFlags(l *launchdService, action string, args []string) error {
	fl := flag.NewFlagSet("service "+action, flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", "", "expected directory of the Node service")
	asJSON := fl.Bool("json", false, "print result as JSON")
	var force *bool
	if action == "stop" {
		force = fl.Bool("force", false, "stop even if the service is running or its state cannot be confirmed")
	}
	usage := fmt.Sprintf("usage: vandra service %s [--dir DIR] [--json]", action)
	if action == "stop" {
		usage = "usage: vandra service stop [--dir DIR] [--force] [--json]"
	}
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return &exitError{status: 2, err: errors.New(usage)}
		}
		return &exitError{status: 2, err: err}
	}
	if fl.NArg() != 0 {
		return &exitError{status: 2, err: errors.New(usage)}
	}
	// An unset shell variable must not turn the directory check off.
	if *dir == "" {
		var given bool
		fl.Visit(func(f *flag.Flag) { given = given || f.Name == "dir" })
		if given {
			return &exitError{status: 2, err: errors.New("--dir must not be empty")}
		}
	}
	l.expectedDir = ""
	if *dir != "" {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		l.expectedDir = abs
	}
	l.asJSON = *asJSON
	l.force = force != nil && *force
	return nil
}

func (s *service) installMessage(opts nodeOptions) string {
	addresses := "http://" + *opts.listen
	if *opts.httpsListen != "" {
		addresses += " and https://" + *opts.httpsListen
	}
	return fmt.Sprintf("The Node runs at login, serving on %s.\nPair a browser with: vandra pair\n", addresses) + s.backend.installHint()
}

func (s *service) configureNode(opts nodeOptions) error {
	_, isLaunchd := s.backend.(*launchdService)
	if isLaunchd {
		if err := validateAgentsFlag(*opts.agents); err != nil {
			return err
		}
	}
	https, err := opts.httpsConfig()
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(*opts.dir)
	if err != nil {
		return err
	}
	args := []string{"node", "--dir", dir, "--listen", *opts.listen, "--agents", *opts.agents,
		"--invite=false", "--log", filepath.Join(s.logs, "node.log")}
	if *opts.scratch != "" {
		scratch, err := filepath.Abs(*opts.scratch)
		if err != nil {
			return err
		}
		args = append(args, "--scratch", scratch)
	}
	if *opts.networkName != "" {
		args = append(args, "--network-name", *opts.networkName)
	}
	if https != nil {
		args = append(args, "--https-listen", https.Listen, "--tls-cert", https.CertFile, "--tls-key", https.KeyFile)
	}
	relays, err := opts.relayConfig()
	if err != nil {
		return err
	}
	if relays != nil {
		for _, url := range *relays {
			args = append(args, "--relay", url)
		}
	}
	if opts.exit != nil && opts.exit.value != nil {
		args = append(args, "--exit="+strconv.FormatBool(*opts.exit.value))
	}
	if *opts.lan {
		args = append(args, "--lan")
	}
	if opts.lanAPI != nil && *opts.lanAPI {
		args = append(args, "--lan-api")
	}
	if isLaunchd {
		if _, err := parseNode(args[1:], flag.ContinueOnError); err != nil {
			return err
		}
	}
	s.args = args
	return nil
}
