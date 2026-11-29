package main

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// serviceLabel names the Node's launchd job.
const serviceLabel = "vandra.node"

type launchdService struct {
	*service
	plist  string // where the job is defined
	domain string // the user's launchd domain, gui/<uid>
}

func newLaunchdService(s *service, home string) *launchdService {
	s.logs = filepath.Join(home, "Library", "Logs", "Vandra")
	return &launchdService{
		service: s,
		plist:   filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist"),
		domain:  "gui/" + strconv.Itoa(os.Getuid()),
	}
}

func (s *launchdService) installHint() string { return "" }

func (s *launchdService) install() error {
	if err := os.MkdirAll(filepath.Dir(s.plist), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(s.logs, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.plist, s.definition(), 0o644); err != nil {
		return err
	}
	// A job already loaded is replaced; there may be none.
	_, _ = s.command("launchctl", "bootout", s.domain+"/"+serviceLabel)
	if out, err := s.command("launchctl", "bootstrap", s.domain, s.plist); err != nil {
		return fmt.Errorf("launchctl bootstrap: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func (s *launchdService) uninstall() error {
	out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel)
	if rmErr := os.Remove(s.plist); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return rmErr
	}
	if err != nil && !strings.Contains(string(out), "No such process") && !strings.Contains(string(out), "Could not find") {
		return fmt.Errorf("launchctl bootout: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// status says whether the job is loaded and running, as launchctl tells.
func (s *launchdService) status() (string, error) {
	out, err := s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	if err != nil {
		return "not installed", nil
	}
	state, pid := "", ""
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "state = "); ok && state == "" {
			state = v
		}
		if v, ok := strings.CutPrefix(l, "pid = "); ok && pid == "" {
			pid = v
		}
	}
	if pid != "" {
		return state + ", pid " + pid, nil
	}
	return cmp.Or(state, "installed"), nil
}

// definition is the job's property list: started at login and again if it
// fails, never more often than every ten seconds.
func (s *launchdService) definition() []byte {
	var b bytes.Buffer
	esc := func(v string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(v))
		return e.String()
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + serviceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range append([]string{s.exe}, s.args...) {
		b.WriteString("\t\t<string>" + esc(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	for _, kv := range s.env {
		b.WriteString("\t\t<key>" + esc(kv[0]) + "</key>\n\t\t<string>" + esc(kv[1]) + "</string>\n")
	}
	b.WriteString(`	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>StandardErrorPath</key>
	<string>` + esc(filepath.Join(s.logs, "launchd.log")) + `</string>
</dict>
</plist>
`)
	return b.Bytes()
}
