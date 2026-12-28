package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode"
)

const systemdUnit = "vandra.service"

// serviceMarker is set in the unit's environment: a Node that sees it
// knows systemd starts it again when it exits for an update.
const serviceMarker = "VANDRA_SERVICE"

type systemdService struct {
	*service
	unit     string
	username string
}

func newSystemdService(s *service, home string, getenv func(string) string) *systemdService {
	config, state := getenv("XDG_CONFIG_HOME"), getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	if !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	s.logs = filepath.Join(state, "vandra")
	username := getenv("USER")
	if u, err := user.Current(); err == nil {
		username = u.Username
	}
	return &systemdService{
		service:  s,
		unit:     filepath.Join(config, "systemd", "user", systemdUnit),
		username: username,
	}
}

func (s *systemdService) install() error {
	b, err := s.definition()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.unit), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(s.logs, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.unit, b, 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", systemdUnit}, {"restart", systemdUnit}} {
		if out, err := s.command("systemctl", append([]string{"--user"}, args...)...); err != nil {
			return fmt.Errorf("systemctl --user %s: %w: %s", args[0], err, bytes.TrimSpace(out))
		}
	}
	return nil
}

func (s *systemdService) uninstall() error {
	out, err := s.command("systemctl", "--user", "disable", "--now", systemdUnit)
	if err != nil && !strings.Contains(string(out), "not loaded") && !strings.Contains(string(out), "does not exist") && !strings.Contains(string(out), "No such file") {
		return fmt.Errorf("systemctl --user disable: %w: %s", err, bytes.TrimSpace(out))
	}
	if err := os.Remove(s.unit); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if out, err := s.command("systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func (s *systemdService) status() (string, error) {
	out, err := s.command("systemctl", "--user", "show", systemdUnit, "--property=LoadState,ActiveState,SubState,MainPID")
	if err != nil {
		return "not installed", nil
	}
	var load, active, sub, pid string
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "LoadState":
			load = value
		case "ActiveState":
			active = value
		case "SubState":
			sub = value
		case "MainPID":
			pid = value
		}
	}
	if load == "not-found" {
		return "not installed", nil
	}
	state := cmp.Or(active, "installed")
	if sub != "" {
		state += " (" + sub + ")"
	}
	if pid != "" && pid != "0" {
		state += ", pid " + pid
	}
	return state, nil
}

func (s *systemdService) start() (string, error) {
	return "", fmt.Errorf("vandra service start is not implemented on Linux (systemd); run \"systemctl --user start %s\"", systemdUnit)
}

func (s *systemdService) stop() (string, error) {
	return "", fmt.Errorf("vandra service stop is not implemented on Linux (systemd); run \"systemctl --user stop %s\"", systemdUnit)
}

func (s *systemdService) repair() (string, error) {
	return "", errors.New("vandra service repair is not implemented on Linux (systemd); re-run \"vandra service install\" to rewrite the unit")
}

func (s *systemdService) installHint() string {
	out, err := s.command("loginctl", "show-user", s.username, "--property=Linger", "--value")
	if err == nil && strings.TrimSpace(string(out)) == "yes" {
		return ""
	}
	return "To keep it running without a login session, run: loginctl enable-linger " + s.username + "\n"
}

func (s *systemdService) definition() ([]byte, error) {
	var args []string
	for _, arg := range append([]string{s.exe}, s.args...) {
		quoted, err := systemdQuote(arg)
		if err != nil {
			return nil, fmt.Errorf("command line: %w", err)
		}
		args = append(args, strings.ReplaceAll(quoted, "$", "$$"))
	}
	var b strings.Builder
	b.WriteString(`[Unit]
Description=Vandra Node
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=` + strings.Join(args, " ") + "\n")
	for _, kv := range append(s.env[:len(s.env):len(s.env)], [2]string{serviceMarker, "systemd"}) {
		quoted, err := systemdQuote(kv[0] + "=" + kv[1])
		if err != nil {
			return nil, fmt.Errorf("environment %s: %w", kv[0], err)
		}
		b.WriteString("Environment=" + quoted + "\n")
	}
	b.WriteString(`# An update ends the Node with a failing status for this to start the
# new build.
Restart=on-failure
RestartSec=10
# Like launchd, stop only the Node so agents it started survive for handoff.
# The default control-group mode would kill those agents too.
KillMode=process

[Install]
WantedBy=default.target
`)
	return []byte(b.String()), nil
}

func systemdQuote(value string) (string, error) {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return "", errors.New("service value contains a control character")
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(value) + `"`, nil
}
