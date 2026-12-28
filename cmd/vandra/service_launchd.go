package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/openvandra/vandra/internal/node"
)

// serviceLabel names the Node's launchd job.
const serviceLabel = "vandra.node"

type launchdService struct {
	*service
	plist         string // where the job is defined
	domain        string // the user's launchd domain, gui/<uid>
	expectedDir   string // optional --dir passed to service commands
	asJSON        bool   // optional --json passed to service commands
	force         bool   // optional --force passed to `service stop`
	probeHealth   func(dir string) (node.HealthInfo, error)
	probeActivity func(dir string) (node.ActivityInfo, error)
	probePort     func(addr string) bool
	checkExe      func(path string) error
}

type launchdStatus struct {
	State    string `json:"state"`
	PID      int    `json:"pid,omitempty"`
	Version  string `json:"version,omitempty"`
	Dir      string `json:"dir,omitempty"`
	Listen   string `json:"listen,omitempty"`
	Runner   string `json:"runner,omitempty"`
	Failures int    `json:"failures,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

func newLaunchdService(s *service, home string) *launchdService {
	s.logs = filepath.Join(home, "Library", "Logs", "Vandra")
	return &launchdService{
		service:       s,
		plist:         filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist"),
		domain:        "gui/" + strconv.Itoa(os.Getuid()),
		probeHealth:   node.Health,
		probeActivity: node.Activity,
		probePort:     tcpPortInUse,
		checkExe:      checkServiceExe,
	}
}

func (s *launchdService) installHint() string { return "" }

func (s *launchdService) isDisabled() bool {
	out, err := s.command("launchctl", "print-disabled", s.domain)
	return err == nil && isLaunchdDisabled(out, serviceLabel)
}

func (s *launchdService) install() error {
	if err := s.validateArgs(); err != nil {
		return err
	}
	b := s.definition()
	if _, err := parseLaunchdPlist(b); err != nil {
		return fmt.Errorf("invalid service definition: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.plist), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(s.logs, 0o700); err != nil {
		return err
	}
	if err := ensurePrivateFile(filepath.Join(s.logs, "launchd.log")); err != nil {
		return err
	}
	prev, prevErr := os.ReadFile(s.plist)
	hadPrev := prevErr == nil
	if prevErr != nil && !errors.Is(prevErr, os.ErrNotExist) {
		return prevErr
	}
	restorePlist := func() error {
		if hadPrev {
			return writeFileAtomic(s.plist, prev, 0o644)
		}
		if err := os.Remove(s.plist); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := writeFileAtomic(s.plist, b, 0o644); err != nil {
		return err
	}
	// Reset crash-loop diagnostics on explicit install so a repaired service
	// starts with a clean slate.
	_ = os.Remove(filepath.Join(s.logs, launchdStateFile))
	// A job already loaded is replaced; ignore only "not loaded" errors.
	wasLoaded := false
	if out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel); err == nil {
		wasLoaded = true
	} else if !isLaunchdNotLoaded(out) {
		if rErr := restorePlist(); rErr != nil {
			return fmt.Errorf("launchctl bootout: %w: %s (rollback failed: %v)", err, bytes.TrimSpace(out), rErr)
		}
		return fmt.Errorf("launchctl bootout: %w: %s", err, bytes.TrimSpace(out))
	}
	if out, err := s.command("launchctl", "bootstrap", s.domain, s.plist); err != nil {
		disabled := s.isDisabled()
		var notes []string
		if rErr := restorePlist(); rErr != nil {
			notes = append(notes, fmt.Sprintf("rollback failed to restore plist: %v", rErr))
		} else if hadPrev && wasLoaded && !disabled {
			if rOut, reloadErr := s.command("launchctl", "bootstrap", s.domain, s.plist); reloadErr != nil {
				notes = append(notes, fmt.Sprintf("restored previous plist, but failed to reload previous service: %v: %s", reloadErr, bytes.TrimSpace(rOut)))
			} else {
				notes = append(notes, "restored and reloaded previous service")
			}
		}
		suffix := ""
		if len(notes) > 0 {
			suffix = " (" + strings.Join(notes, "; ") + ")"
		}
		if disabled {
			return fmt.Errorf("launchctl bootstrap: service is disabled in System Settings > Login Items: %w: %s%s", err, bytes.TrimSpace(out), suffix)
		}
		return fmt.Errorf("launchctl bootstrap: %w: %s%s", err, bytes.TrimSpace(out), suffix)
	}
	return nil
}

func (s *launchdService) uninstall() error {
	out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel)
	if rmErr := os.Remove(s.plist); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return rmErr
	}
	_ = os.Remove(filepath.Join(s.logs, launchdStateFile))
	if err != nil && !isLaunchdNotLoaded(out) {
		return fmt.Errorf("launchctl bootout: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// status reports the service state using launchctl, the installed plist,
// crash-loop diagnostics, and a read-only health check.
func (s *launchdService) status() (string, error) {
	st := s.inspectStatus()
	if s.asJSON {
		b, err := json.Marshal(st)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return formatLaunchdStatus(st), nil
}

func (s *launchdService) inspectStatus() launchdStatus {
	plistBytes, plistErr := os.ReadFile(s.plist)
	hasPlist := plistErr == nil

	printOut, printErr := s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	loaded := printErr == nil
	info := parseLaunchdPrint(printOut)

	disabled := s.isDisabled()

	if !hasPlist && !loaded {
		if plistErr != nil && !errors.Is(plistErr, os.ErrNotExist) {
			return launchdStatus{State: "wrong directory", Detail: plistErr.Error()}
		}
		return launchdStatus{State: "not installed"}
	}

	var plist launchdPlist
	if hasPlist {
		var err error
		plist, err = parseLaunchdPlist(plistBytes)
		if err != nil || plist.Dir == "" {
			if disabled && info.state != "running" {
				return launchdStatus{State: "disabled", Detail: "disabled by macOS; enable in System Settings > Login Items"}
			}
			detail := "service definition is missing --dir"
			if err != nil {
				detail = "invalid service definition: " + err.Error()
			}
			return launchdStatus{State: "wrong directory", Detail: detail}
		}
	}

	if disabled && info.state != "running" {
		return launchdStatus{
			State:  "disabled",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "disabled by macOS; enable in System Settings > Login Items",
		}
	}

	if s.expectedDir != "" && plist.Dir != "" && !sameResolvedPath(plist.Dir, s.expectedDir) {
		return launchdStatus{
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("configured for %s, expected %s", plist.Dir, s.expectedDir),
		}
	}

	runState, hasRunState := readLaunchdRunState(filepath.Join(s.logs, launchdStateFile))
	probeHealth := s.probeHealth
	if probeHealth == nil {
		probeHealth = node.Health
	}

	if loaded && info.state == "running" && info.pid > 0 {
		if plist.Dir != "" {
			health, err := probeHealth(plist.Dir)
			switch {
			case err == nil:
				if health.Dir != "" && !sameResolvedPath(health.Dir, plist.Dir) {
					return launchdStatus{
						State:   "wrong directory",
						PID:     info.pid,
						Version: health.Version,
						Dir:     health.Dir,
						Listen:  cmp.Or(health.Listen, plist.Listen),
						Runner:  health.Runner,
						Detail:  fmt.Sprintf("configured for %s, running Node uses %s", plist.Dir, health.Dir),
					}
				}
				if (health.PID > 0 && health.PID != info.pid) || (health.PID == 0 && health.Runner != "" && health.Runner != node.RunnerService) {
					return launchdStatus{
						State:   "wrong directory",
						PID:     info.pid,
						Version: health.Version,
						Dir:     plist.Dir,
						Listen:  cmp.Or(health.Listen, plist.Listen),
						Runner:  health.Runner,
						Detail:  fmt.Sprintf("launchd pid %d does not match Node answering in %s (%s, pid %d)", info.pid, plist.Dir, cmp.Or(health.Runner, "unknown"), health.PID),
					}
				}
				detail := ""
				if !plist.HasServiceMarker {
					detail = "legacy service definition without VANDRA_SERVICE; run \"vandra service install\" to update"
				}
				return launchdStatus{
					State:   "running",
					PID:     info.pid,
					Version: health.Version,
					Dir:     cmp.Or(health.Dir, plist.Dir),
					Listen:  cmp.Or(health.Listen, plist.Listen),
					Runner:  health.Runner,
					Detail:  detail,
				}
			case errors.Is(err, node.ErrHealthUnsupported):
				return launchdStatus{
					State:  "running",
					PID:    info.pid,
					Dir:    plist.Dir,
					Listen: plist.Listen,
					Runner: "unknown",
					Detail: "older Node without health check support",
				}
			default:
				if dirErr := checkServiceDir(plist.Dir); dirErr != nil {
					return launchdStatus{State: "wrong directory", PID: info.pid, Dir: plist.Dir, Detail: dirErr.Error()}
				}
				return launchdStatus{
					State:  "running",
					PID:    info.pid,
					Dir:    plist.Dir,
					Listen: plist.Listen,
					Detail: "process is alive, but health check did not confirm configured directory",
				}
			}
		}
		return launchdStatus{State: "running", PID: info.pid}
	}

	if plist.Dir != "" {
		if dirErr := checkServiceDir(plist.Dir); dirErr != nil {
			return launchdStatus{
				State:    "wrong directory",
				Dir:      plist.Dir,
				Listen:   plist.Listen,
				Failures: runState.ConsecutiveFailures,
				Detail:   dirErr.Error(),
			}
		}
	}
	if hasRunState && runState.LastFailureKind == failureBadDir {
		return launchdStatus{
			State:    "wrong directory",
			Dir:      cmp.Or(plist.Dir, runState.Dir),
			Listen:   cmp.Or(plist.Listen, runState.Listen),
			Failures: runState.ConsecutiveFailures,
			Detail:   runState.LastFailureError,
		}
	}

	listen := cmp.Or(plist.Listen, runState.Listen)

	// Check whether another Vandra process (including an older build without
	// health support) owns the configured directory before port/crash checks,
	// since an active app or manual Node also occupies the default port.
	if plist.Dir != "" {
		health, err := probeHealth(plist.Dir)
		switch {
		case err == nil:
			return launchdStatus{
				State:   "stopped",
				Dir:     plist.Dir,
				Listen:  listen,
				PID:     health.PID,
				Version: health.Version,
				Runner:  health.Runner,
				Detail:  fmt.Sprintf("directory is currently used by %s (pid %d)", cmp.Or(health.Runner, "another Node"), health.PID),
			}
		case errors.Is(err, node.ErrHealthUnsupported):
			return launchdStatus{
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: listen,
				Runner: "unknown",
				Detail: "directory is currently used by an older Node without health check support",
			}
		}
	}
	if hasRunState && runState.LastFailureKind == failureDirBusy {
		return launchdStatus{
			State:    "stopped",
			Dir:      cmp.Or(plist.Dir, runState.Dir),
			Listen:   listen,
			Failures: runState.ConsecutiveFailures,
			Detail:   cmp.Or(runState.LastFailureError, "directory is locked by another Node"),
		}
	}

	portBusy := listen != "" && s.probePort != nil && s.probePort(listen)
	if portBusy {
		detail := fmt.Sprintf("address %s is already in use", listen)
		if hasRunState && runState.StoppedForFailures && runState.LastFailureKind == failurePortConflict {
			detail += fmt.Sprintf(" (automatic restarts stopped after %d failures)", runState.ConsecutiveFailures)
		}
		return launchdStatus{
			State:    "port conflict",
			Dir:      cmp.Or(plist.Dir, runState.Dir),
			Listen:   listen,
			Failures: runState.ConsecutiveFailures,
			Detail:   detail,
		}
	}
	if hasRunState && runState.LastFailureKind == failurePortConflict {
		detail := fmt.Sprintf("last startup hit a port conflict on %s (port is now free)", cmp.Or(listen, "configured port"))
		if runState.StoppedForFailures {
			detail = fmt.Sprintf("automatic restarts stopped after %d failures due to port conflict on %s (port is now free)", runState.ConsecutiveFailures, cmp.Or(listen, "configured port"))
		}
		return launchdStatus{
			State:    "stopped",
			Dir:      cmp.Or(plist.Dir, runState.Dir),
			Listen:   listen,
			Failures: runState.ConsecutiveFailures,
			Detail:   detail,
		}
	}

	if hasRunState && (runState.StoppedForFailures || runState.ConsecutiveFailures >= 2) {
		detail := fmt.Sprintf("failed %d times in a row", runState.ConsecutiveFailures)
		if runState.StoppedForFailures {
			detail = fmt.Sprintf("automatic restarts stopped after %d consecutive failures", runState.ConsecutiveFailures)
		}
		if runState.LastFailureError != "" {
			detail += ": " + runState.LastFailureError
		}
		return launchdStatus{
			State:    "crash loop",
			Dir:      cmp.Or(plist.Dir, runState.Dir),
			Listen:   listen,
			Failures: runState.ConsecutiveFailures,
			Detail:   detail,
		}
	}
	if !hasRunState && loaded && info.hasExit && info.lastExit != 0 && info.runs >= 2 {
		return launchdStatus{
			State:  "crash loop",
			Dir:    plist.Dir,
			Listen: listen,
			Detail: fmt.Sprintf("no failure state recorded; launchd observed %d total runs, last exit code %s", info.runs, cmp.Or(info.lastExitRaw, strconv.Itoa(info.lastExit))),
		}
	}

	if !loaded {
		return launchdStatus{State: "stopped", Dir: plist.Dir, Listen: listen, Detail: "installed but not loaded"}
	}
	detail := cmp.Or(info.state, "not running")
	if info.hasExit && info.lastExit != 0 {
		detail += fmt.Sprintf(" (last exit code %s)", cmp.Or(info.lastExitRaw, strconv.Itoa(info.lastExit)))
	}
	return launchdStatus{State: "stopped", Dir: plist.Dir, Listen: listen, Detail: detail}
}

func formatLaunchdStatus(st launchdStatus) string {
	switch st.State {
	case "not installed":
		return "not installed"
	case "running":
		parts := []string{"running"}
		if st.PID > 0 {
			parts = append(parts, fmt.Sprintf("pid %d", st.PID))
		}
		if st.Version != "" {
			parts = append(parts, "version "+st.Version)
		}
		if st.Dir != "" {
			parts = append(parts, "dir "+st.Dir)
		}
		out := strings.Join(parts, ", ")
		if st.Detail != "" {
			out += " (" + st.Detail + ")"
		}
		return out
	default:
		out := st.State
		if st.Detail != "" {
			out += ": " + st.Detail
		}
		if st.Dir != "" && !strings.Contains(out, st.Dir) {
			out += " (dir " + st.Dir + ")"
		}
		return out
	}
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
	hasMarker := false
	for _, kv := range s.env {
		if kv[0] == serviceMarker {
			hasMarker = true
		}
		b.WriteString("\t\t<key>" + esc(kv[0]) + "</key>\n\t\t<string>" + esc(kv[1]) + "</string>\n")
	}
	if !hasMarker {
		b.WriteString("\t\t<key>" + serviceMarker + "</key>\n\t\t<string>launchd</string>\n")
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

func (s *launchdService) validateArgs() error {
	if s.exe == "" || strings.ContainsFunc(s.exe, unicode.IsControl) {
		return errors.New("service executable contains an invalid character")
	}
	for _, arg := range s.args {
		if strings.ContainsFunc(arg, unicode.IsControl) {
			return errors.New("service argument contains a control character")
		}
	}
	for _, kv := range s.env {
		if kv[0] == "" || strings.ContainsFunc(kv[0], unicode.IsControl) || strings.ContainsFunc(kv[1], unicode.IsControl) {
			return fmt.Errorf("service environment %s contains a control character", kv[0])
		}
	}
	if len(s.args) > 0 && s.args[0] == "node" {
		o, err := parseNode(s.args[1:], flag.ContinueOnError)
		if err != nil {
			return err
		}
		if err := validateAgentsFlag(*o.agents); err != nil {
			return err
		}
	}
	return nil
}
