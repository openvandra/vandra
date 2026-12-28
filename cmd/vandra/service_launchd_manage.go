package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

type launchdActionResult struct {
	Action   string   `json:"action"`
	Result   string   `json:"result"`
	State    string   `json:"state"`
	PID      int      `json:"pid,omitempty"`
	Version  string   `json:"version,omitempty"`
	Dir      string   `json:"dir,omitempty"`
	Listen   string   `json:"listen,omitempty"`
	Runner   string   `json:"runner,omitempty"`
	Failures int      `json:"failures,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Changes  []string `json:"changes,omitempty"`
}

func (s *launchdService) checkExecutable(path string) error {
	if s.checkExe != nil {
		return s.checkExe(path)
	}
	return checkServiceExe(path)
}

func (s *launchdService) queryHealth(dir string) (node.HealthInfo, error) {
	if s.probeHealth != nil {
		return s.probeHealth(dir)
	}
	return node.Health(dir)
}

func (s *launchdService) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *launchdService) sleepFor(d time.Duration) {
	if s.sleep != nil {
		s.sleep(d)
		return
	}
	time.Sleep(d)
}

func (s *launchdService) formatAction(res launchdActionResult, retErr error) (string, error) {
	if s.asJSON {
		b, err := json.Marshal(res)
		if err != nil {
			return "", err
		}
		return string(b), retErr
	}
	if retErr != nil {
		return "", retErr
	}
	return formatLaunchdActionText(res), nil
}

func formatLaunchdActionText(r launchdActionResult) string {
	statusSummary := formatLaunchdStatus(launchdStatus{
		State:    r.State,
		PID:      r.PID,
		Version:  r.Version,
		Dir:      r.Dir,
		Listen:   r.Listen,
		Runner:   r.Runner,
		Failures: r.Failures,
		Detail:   r.Detail,
	})
	switch r.Result {
	case "started":
		return "started: " + statusSummary
	case "already running":
		return "already running: " + statusSummary
	case "stopped":
		if r.Detail != "" {
			out := "stopped: " + r.Detail
			if r.Dir != "" && !strings.Contains(out, r.Dir) {
				out += " (dir " + r.Dir + ")"
			}
			return out
		}
		if r.Dir != "" {
			return "stopped (dir " + r.Dir + ")"
		}
		return "stopped"
	case "already stopped":
		out := "already stopped"
		if r.Detail != "" {
			out += ": " + r.Detail
		}
		if r.Dir != "" && !strings.Contains(out, r.Dir) {
			out += " (dir " + r.Dir + ")"
		}
		return out
	case "repaired":
		header := "repaired"
		if len(r.Changes) > 0 {
			header += " (" + strings.Join(r.Changes, ", ") + ")"
		}
		return header + ": " + statusSummary
	case "unchanged":
		return "no repairs needed: " + statusSummary
	default:
		return r.Result + ": " + statusSummary
	}
}

func actionFromStatus(action, result string, st launchdStatus) launchdActionResult {
	return launchdActionResult{
		Action:   action,
		Result:   result,
		State:    st.State,
		PID:      st.PID,
		Version:  st.Version,
		Dir:      st.Dir,
		Listen:   st.Listen,
		Runner:   st.Runner,
		Failures: st.Failures,
		Detail:   st.Detail,
	}
}

func (s *launchdService) inspectPrint() (loaded, notLoaded bool, info launchdPrintInfo, raw []byte, err error) {
	raw, err = s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	if err == nil {
		return true, false, parseLaunchdPrint(raw), raw, nil
	}
	if isLaunchdNotLoaded(raw) {
		return false, true, launchdPrintInfo{}, raw, nil
	}
	return false, false, launchdPrintInfo{}, raw, err
}

func (s *launchdService) start() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}

	plistBytes, _, plistErr := readRegularFile(s.plist)
	hasPlist := plistErr == nil
	loaded, notLoaded, info, printOut, printErr := s.inspectPrint()
	if printErr != nil {
		return fail(launchdActionResult{
			Action: "start",
			Result: "failed",
			State:  "unknown",
			Detail: fmt.Sprintf("launchctl print: %v: %s", printErr, bytes.TrimSpace(printOut)),
		})
	}
	disabled := s.isDisabled()

	if !hasPlist && notLoaded {
		if plistErr != nil && !errors.Is(plistErr, os.ErrNotExist) {
			return fail(launchdActionResult{Action: "start", Result: "failed", State: "wrong directory", Detail: plistErr.Error()})
		}
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "not installed",
			Detail: "service is not installed; run \"vandra service install\"",
		})
	}
	if !hasPlist {
		if plistErr != nil && !errors.Is(plistErr, os.ErrNotExist) {
			return fail(launchdActionResult{Action: "start", Result: "failed", State: "wrong directory", Detail: plistErr.Error()})
		}
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "wrong directory",
			Detail: "service definition file is missing; run \"vandra service install\"",
		})
	}

	plist, err := parseLaunchdPlist(plistBytes)
	if err != nil || plist.Label != serviceLabel || len(plist.Args) < 2 || plist.Args[1] != "node" || plist.Dir == "" {
		if disabled && info.state != "running" {
			return fail(launchdActionResult{
				Action: "start",
				Result: "refused",
				State:  "disabled",
				Detail: "disabled by macOS; enable in System Settings > Login Items",
			})
		}
		var detail string
		switch {
		case err != nil:
			detail = fmt.Sprintf("invalid service definition: %v", err)
		case plist.Label != serviceLabel:
			detail = fmt.Sprintf("service definition label %q does not match %q", plist.Label, serviceLabel)
		case len(plist.Args) < 2 || plist.Args[1] != "node":
			detail = "service definition does not run vandra node"
		default:
			detail = "service definition is missing --dir"
		}
		return fail(launchdActionResult{Action: "start", Result: "refused", State: "wrong directory", Detail: detail})
	}

	if disabled && info.state != "running" {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "disabled",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "disabled by macOS; enable in System Settings > Login Items",
		})
	}

	if s.expectedDir != "" && !sameResolvedPath(plist.Dir, s.expectedDir) {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("configured for %s, expected %s", plist.Dir, s.expectedDir),
		})
	}

	if loaded && info.state == "running" && info.pid > 0 {
		st := s.inspectStatus()
		if isRunningHealthConfirmed(st) {
			return s.formatAction(actionFromStatus("start", "already running", st), nil)
		}
		if st.State == "running" {
			// It may have only just been launched.
			return s.waitForStart()
		}
		return fail(actionFromStatus("start", "refused", st))
	}

	if dirErr := checkServiceDir(plist.Dir); dirErr != nil {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: dirErr.Error(),
		})
	}

	statePath := filepath.Join(s.logs, launchdStateFile)
	stateBytes, _, stateReadErr := readRegularFile(statePath)
	hasRunState := false
	var runState launchdRunState
	switch {
	case stateReadErr == nil:
		if err := json.Unmarshal(stateBytes, &runState); err != nil {
			return fail(launchdActionResult{
				Action: "start",
				Result: "refused",
				State:  "crash loop",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("crash-loop state file is corrupted (%v); run \"vandra service repair\"", err),
			})
		}
		hasRunState = true
	case !errors.Is(stateReadErr, os.ErrNotExist):
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "crash loop",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("cannot read crash-loop state file %s (%v); move it away and start again", statePath, stateReadErr),
		})
	}

	listen := cmp.Or(plist.Listen, runState.Listen)
	if crashLoop, crashDetail := isLaunchdCrashLoop(hasRunState, runState, loaded, info); crashLoop {
		return fail(launchdActionResult{
			Action:   "start",
			Result:   "refused",
			State:    "crash loop",
			Dir:      plist.Dir,
			Listen:   listen,
			Failures: runState.ConsecutiveFailures,
			Detail:   crashDetail + "; inspect logs and run \"vandra service repair\"",
		})
	}

	if exeErr := s.checkExecutable(plist.Args[0]); exeErr != nil {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: listen,
			Detail: fmt.Sprintf("%v; run \"vandra service repair\" to update it", exeErr),
		})
	}

	if health, hErr := s.queryHealth(plist.Dir); hErr == nil {
		// launchd may have started the job itself since it was inspected.
		if nowLoaded, _, now, _, _ := s.inspectPrint(); nowLoaded && now.pid > 0 && now.pid == health.PID {
			return s.waitForStart()
		}
		return fail(launchdActionResult{
			Action:  "start",
			Result:  "refused",
			State:   "stopped",
			Dir:     plist.Dir,
			Listen:  listen,
			PID:     health.PID,
			Version: health.Version,
			Runner:  health.Runner,
			Detail:  fmt.Sprintf("directory is currently used by %s (pid %d)", cmp.Or(health.Runner, "another Node"), health.PID),
		})
	} else if errors.Is(hErr, node.ErrHealthUnsupported) {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: listen,
			Runner: "unknown",
			Detail: "directory is currently used by an older Node without health check support",
		})
	}

	if listen != "" && s.probePort != nil && s.probePort(listen) {
		// The job itself may have taken the port since the health query.
		if nowLoaded, _, now, _, _ := s.inspectPrint(); nowLoaded && now.pid > 0 {
			return s.waitForStart()
		}
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "port conflict",
			Dir:    plist.Dir,
			Listen: listen,
			Detail: fmt.Sprintf("address %s is already in use", listen),
		})
	}

	if !loaded {
		if out, err := s.command("launchctl", "bootstrap", s.domain, s.plist); err != nil {
			if s.isDisabled() {
				return fail(launchdActionResult{
					Action: "start",
					Result: "failed",
					State:  "disabled",
					Dir:    plist.Dir,
					Listen: listen,
					Detail: fmt.Sprintf("launchctl bootstrap: service is disabled in System Settings > Login Items: %v: %s", err, bytes.TrimSpace(out)),
				})
			}
			return fail(launchdActionResult{
				Action: "start",
				Result: "failed",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: listen,
				Detail: fmt.Sprintf("launchctl bootstrap: %v: %s", err, bytes.TrimSpace(out)),
			})
		}
	} else {
		if out, err := s.command("launchctl", "kickstart", s.domain+"/"+serviceLabel); err != nil {
			if isLaunchdNotLoaded(out) {
				if bOut, bErr := s.command("launchctl", "bootstrap", s.domain, s.plist); bErr != nil {
					return fail(launchdActionResult{
						Action: "start",
						Result: "failed",
						State:  "stopped",
						Dir:    plist.Dir,
						Listen: listen,
						Detail: fmt.Sprintf("launchctl bootstrap: %v: %s", bErr, bytes.TrimSpace(bOut)),
					})
				}
			} else {
				return fail(launchdActionResult{
					Action: "start",
					Result: "failed",
					State:  "stopped",
					Dir:    plist.Dir,
					Listen: listen,
					Detail: fmt.Sprintf("launchctl kickstart: %v: %s", err, bytes.TrimSpace(out)),
				})
			}
		}
	}

	return s.waitForStart()
}

// stopCommand names the directory the caller gave, so the suggested command
// still refuses a service that manages another one.
func (s *launchdService) stopCommand() string {
	if s.expectedDir == "" {
		return "vandra service stop --force"
	}
	return "vandra service stop --force --dir '" + strings.ReplaceAll(s.expectedDir, "'", `'\''`) + "'"
}

// isRunningHealthConfirmed needs the data directory too: without a definition
// to read it from, a PID alone does not say which Node is running.
func isRunningHealthConfirmed(st launchdStatus) bool {
	return st.State == "running" && st.PID > 0 && st.Dir != "" && st.Detail != detailHealthUnconfirmed
}

func (s *launchdService) waitForStart() (string, error) {
	timeout := s.startWaitTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	interval := s.startPollInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	deadline := s.clockNow().Add(timeout)

	var st launchdStatus
	for {
		st = s.inspectStatus()
		if isRunningHealthConfirmed(st) {
			return s.formatAction(actionFromStatus("start", "started", st), nil)
		}
		switch st.State {
		case "disabled", "crash loop", "port conflict", "wrong directory", "not installed":
			res := actionFromStatus("start", "failed", st)
			msg := cmp.Or(res.Detail, res.State)
			return s.formatAction(res, errors.New(msg))
		}
		if !s.clockNow().Before(deadline) {
			break
		}
		s.sleepFor(interval)
	}

	detail := fmt.Sprintf("service start not confirmed in time (current state: %s)", formatLaunchdStatus(st))
	res := actionFromStatus("start", "failed", st)
	res.Detail = detail
	return s.formatAction(res, errors.New(detail))
}

func (s *launchdService) stop() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}

	plistBytes, _, plistErr := readRegularFile(s.plist)
	hasPlist := plistErr == nil
	unreadablePlist := plistErr != nil && !errors.Is(plistErr, os.ErrNotExist)

	loaded, notLoaded, info, printOut, printErr := s.inspectPrint()

	// Unloading the job does not need its definition, so --force can still stop
	// what is loaded unless a directory has to be verified first.
	if unreadablePlist && (!s.force || s.expectedDir != "" || notLoaded) {
		return fail(launchdActionResult{Action: "stop", Result: "failed", State: "wrong directory", Detail: plistErr.Error()})
	}

	if !hasPlist && notLoaded {
		return fail(launchdActionResult{
			Action: "stop",
			Result: "refused",
			State:  "not installed",
			Detail: "service is not installed",
		})
	}

	var plist launchdPlist
	var plistParseErr error
	if hasPlist {
		plist, plistParseErr = parseLaunchdPlist(plistBytes)
	}

	if s.expectedDir != "" {
		if !hasPlist || plistParseErr != nil || plist.Label != serviceLabel || plist.Dir == "" {
			detail := "cannot verify service directory"
			if plistParseErr != nil {
				detail = "invalid service definition: " + plistParseErr.Error()
			} else if hasPlist && plist.Label != serviceLabel {
				detail = fmt.Sprintf("service definition label %q does not match %q", plist.Label, serviceLabel)
			}
			return fail(launchdActionResult{
				Action: "stop",
				Result: "refused",
				State:  "wrong directory",
				Detail: detail,
			})
		}
		if !sameResolvedPath(plist.Dir, s.expectedDir) {
			return fail(launchdActionResult{
				Action: "stop",
				Result: "refused",
				State:  "wrong directory",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("configured for %s, expected %s", plist.Dir, s.expectedDir),
			})
		}
	}

	if printErr != nil {
		// Never treat an inspection failure as "already stopped"; --force
		// cannot bypass a failing launchctl print either.
		return fail(launchdActionResult{
			Action: "stop",
			Result: "failed",
			State:  "unknown",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("cannot inspect service state (launchctl print: %v: %s); resolve the launchctl error and check \"vandra service status\"", printErr, bytes.TrimSpace(printOut)),
		})
	}

	if notLoaded {
		return s.formatAction(launchdActionResult{
			Action: "stop",
			Result: "already stopped",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
		}, nil)
	}

	// Loaded in launchd: only "not running" with no PID is idle; "waiting"
	// can be spawned by launchd at any moment and requires --force.
	idle := loaded && info.pid == 0 && isLaunchdIdleState(info.state)
	running := loaded && (info.pid > 0 || info.state == "running")
	waiting := loaded && !running && info.state == "waiting"
	unreadable := loaded && !idle && !running && !waiting

	if running && !s.force {
		return fail(launchdActionResult{
			Action: "stop",
			Result: "refused",
			State:  "running",
			PID:    info.pid,
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "service is running; stopping it will interrupt active work; confirm and pass --force to stop",
		})
	}
	if waiting && !s.force {
		return fail(launchdActionResult{
			Action: "stop",
			Result: "refused",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "service is waiting and launchd may start it at any moment; stopping it may interrupt work; confirm and pass --force to stop",
		})
	}
	if unreadable && !s.force {
		return fail(launchdActionResult{
			Action: "stop",
			Result: "refused",
			State:  "unknown",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "cannot determine whether a service process is running from launchctl print; stopping it may interrupt active work; confirm and pass --force to stop",
		})
	}

	// Re-check immediately before unforced bootout so a job that transitioned
	// out of idle is not unloaded without --force.
	if !s.force {
		reLoaded, reNotLoaded, reInfo, reOut, reErr := s.inspectPrint()
		if reErr != nil {
			return fail(launchdActionResult{
				Action: "stop",
				Result: "failed",
				State:  "unknown",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("cannot inspect service state before unload (launchctl print: %v: %s)", reErr, bytes.TrimSpace(reOut)),
			})
		}
		if reNotLoaded {
			return s.formatAction(launchdActionResult{
				Action: "stop",
				Result: "already stopped",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
			}, nil)
		}
		if reLoaded && (reInfo.pid != 0 || !isLaunchdIdleState(reInfo.state)) {
			state := "unknown"
			if reInfo.pid > 0 || reInfo.state == "running" {
				state = "running"
			} else if reInfo.state == "waiting" {
				state = "stopped"
			}
			return fail(launchdActionResult{
				Action: "stop",
				Result: "refused",
				State:  state,
				PID:    reInfo.pid,
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: "service state changed before unload; confirm and pass --force to stop",
			})
		}
	}

	// bootout unloads the job from the current login session so launchd does
	// not immediately relaunch it, while leaving the plist intact and enabled
	// so it starts again at next login unless uninstalled.
	if out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel); err != nil {
		if !unreadable && isLaunchdNotLoaded(out) {
			return s.formatAction(launchdActionResult{
				Action: "stop",
				Result: "already stopped",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
			}, nil)
		}
		state := "running"
		if unreadable {
			state = "unknown"
		} else if idle || waiting {
			state = "stopped"
		}
		return fail(launchdActionResult{
			Action: "stop",
			Result: "failed",
			State:  state,
			PID:    info.pid,
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("launchctl bootout: %v: %s", err, bytes.TrimSpace(out)),
		})
	}

	detail := "service unloaded; it will start again at next login unless uninstalled"
	if s.force && !idle {
		detail = "service unloaded with --force; it will start again at next login unless uninstalled"
	}
	return s.formatAction(launchdActionResult{
		Action: "stop",
		Result: "stopped",
		State:  "stopped",
		Dir:    plist.Dir,
		Listen: plist.Listen,
		Detail: detail,
	}, nil)
}

func (s *launchdService) verifyOwnedPlist(origBytes []byte) (launchdPlist, *launchdService, error) {
	plist, err := parseLaunchdPlist(origBytes)
	if err != nil {
		return launchdPlist{}, nil, err
	}
	if plist.Label != serviceLabel || len(plist.Args) < 2 || plist.Args[1] != "node" || !plist.HasServiceMarker {
		return launchdPlist{}, nil, errors.New("not a current Vandra service definition")
	}

	// Parse using only service install's flag subset (plus the two flags
	// configureNode emits) and regenerate via configureNode to reject extra,
	// positional, duplicate, or install-unsupported flags.
	fl := flag.NewFlagSet("service repair", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	opts := nodeFlags(fl)
	invite := fl.Bool("invite", true, "")
	logPath := fl.String("log", "", "")
	*opts.dir = ""
	*opts.scratch = ""
	if err := fl.Parse(plist.Args[2:]); err != nil {
		return launchdPlist{}, nil, err
	}
	if fl.NArg() != 0 {
		return launchdPlist{}, nil, errors.New("unexpected positional arguments")
	}
	wantLog := filepath.Join(s.logs, "node.log")
	if *opts.dir == "" || *invite || *logPath != wantLog {
		return launchdPlist{}, nil, errors.New("service arguments do not match installer output")
	}
	if logInfo, lErr := os.Lstat(wantLog); lErr == nil && (logInfo.Mode()&os.ModeSymlink != 0 || !logInfo.Mode().IsRegular()) {
		return launchdPlist{}, nil, errors.New("service log path is not a regular file")
	}

	svcCopy := *s.service
	svcCopy.exe = plist.Args[0]
	svcCopy.env = onlyPathAndHomeEnv(plist.Env)
	candidate := *s
	candidate.service = &svcCopy
	svcCopy.backend = &candidate
	if err := svcCopy.configureNode(opts); err != nil {
		return launchdPlist{}, nil, err
	}
	if !slices.Equal(svcCopy.args, plist.Args[1:]) {
		return launchdPlist{}, nil, errors.New("service arguments differ from installer format")
	}
	if !bytes.Equal(candidate.definition(), origBytes) {
		return launchdPlist{}, nil, errors.New("service definition differs from installer format")
	}
	return plist, &candidate, nil
}

func (s *launchdService) repair() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}
	unrecognizedHint := fmt.Sprintf("refusing to modify unrecognized, modified, or legacy service definition at %s; back it up, then run \"vandra service uninstall\" and \"vandra service install\"", s.plist)

	loaded, notLoaded, info, printOut, printErr := s.inspectPrint()
	if printErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "unknown",
			Detail: fmt.Sprintf("launchctl print: %v: %s", printErr, bytes.TrimSpace(printOut)),
		})
	}
	if loaded {
		if info.pid > 0 || info.state == "running" {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "running",
				PID:    info.pid,
				Detail: fmt.Sprintf("service is running; run \"%s\" before repairing", s.stopCommand()),
			})
		}
		if info.state == "waiting" {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "stopped",
				Detail: fmt.Sprintf("service is waiting and launchd may start it at any moment; run \"%s\" before repairing", s.stopCommand()),
			})
		}
		if !isLaunchdIdleState(info.state) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "unknown",
				Detail: fmt.Sprintf("cannot confirm the service is stopped from launchctl print; check \"vandra service status\" or run \"%s\" first", s.stopCommand()),
			})
		}
	}

	origPlistBytes, origPlistInfo, readErr := readRegularFile(s.plist)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			if notLoaded {
				return fail(launchdActionResult{
					Action: "repair",
					Result: "refused",
					State:  "not installed",
					Detail: "service is not installed; run \"vandra service install\"",
				})
			}
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "wrong directory",
				Detail: "service definition file is missing; run \"vandra service install\"",
			})
		}
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Detail: fmt.Sprintf("%v; back it up, then run \"vandra service uninstall\" and \"vandra service install\"", readErr),
		})
	}
	origPlistMode := origPlistInfo.Mode().Perm()

	plist, candidate, ownErr := s.verifyOwnedPlist(origPlistBytes)
	if ownErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Detail: unrecognizedHint,
		})
	}

	if s.expectedDir != "" && !sameResolvedPath(plist.Dir, s.expectedDir) {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("configured for %s, expected %s", plist.Dir, s.expectedDir),
		})
	}
	if dirErr := checkServiceDir(plist.Dir); dirErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: dirErr.Error(),
		})
	}

	if s.isDisabled() {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "disabled",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: "disabled by macOS; enable in System Settings > Login Items before repairing",
		})
	}

	statePath := filepath.Join(s.logs, launchdStateFile)
	origStateBytes, origStateInfo, stateReadErr := readRegularFile(statePath)
	hadOrigState := stateReadErr == nil
	if stateReadErr != nil && !errors.Is(stateReadErr, os.ErrNotExist) {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("cannot read crash-loop state %s: %v", statePath, stateReadErr),
		})
	}
	var origStateMode os.FileMode = 0o600
	stateCorrupt := false
	if hadOrigState {
		origStateMode = origStateInfo.Mode().Perm()
		var runState launchdRunState
		if json.Unmarshal(origStateBytes, &runState) != nil {
			stateCorrupt = true
		}
	}

	var changes []string
	needPlistWrite := false
	needStateReset := false
	needReload := false
	var repairedBytes []byte

	if !sameResolvedPath(plist.Args[0], s.exe) || s.checkExecutable(plist.Args[0]) != nil {
		if exeErr := s.checkExecutable(s.exe); exeErr != nil {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: exeErr.Error(),
			})
		}
		candidate.exe = s.exe
		if err := candidate.validateArgs(); err != nil {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "wrong directory",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: err.Error(),
			})
		}
		repairedBytes = candidate.definition()
		if _, err := parseLaunchdPlist(repairedBytes); err != nil {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "wrong directory",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("invalid repaired service definition: %v", err),
			})
		}
		needPlistWrite = true
		changes = append(changes, "updated executable path")
	}

	if hadOrigState {
		needStateReset = true
		if stateCorrupt {
			changes = append(changes, "removed corrupted crash-loop state")
		} else {
			changes = append(changes, "reset crash-loop failure counter")
		}
	} else if loaded && info.hasExit && info.lastExit != 0 && info.runs >= 2 {
		needReload = true
		changes = append(changes, "reloaded service after repeated crashes")
	}

	if !needPlistWrite && !needStateReset && !needReload {
		st := s.inspectStatus()
		return s.formatAction(actionFromStatus("repair", "unchanged", st), nil)
	}

	// Re-verify files immediately before mutating to reduce the window for
	// overwriting concurrent replacements.
	if needPlistWrite {
		curBytes, curInfo, err := readRegularFile(s.plist)
		if err != nil || !os.SameFile(origPlistInfo, curInfo) || !bytes.Equal(curBytes, origPlistBytes) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: "service definition changed before repair could write it; aborting without overwriting",
			})
		}
	}
	if needStateReset {
		curState, curStateInfo, err := readRegularFile(statePath)
		if err != nil || !os.SameFile(origStateInfo, curStateInfo) || !bytes.Equal(curState, origStateBytes) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: "crash-loop state changed before repair could reset it; aborting",
			})
		}
	}

	plistWritten := false
	var writtenPlistInfo os.FileInfo
	stateRemoved := false
	bootedOut := false

	rollback := func() []string {
		var notes []string
		plistOK := true
		plistReplaced := false
		if plistWritten {
			curBytes, curInfo, rErr := readRegularFile(s.plist)
			if rErr != nil || (writtenPlistInfo != nil && !os.SameFile(writtenPlistInfo, curInfo)) || !bytes.Equal(curBytes, repairedBytes) {
				plistOK = false
				plistReplaced = true
				notes = append(notes, "rollback skipped restoring plist because it was modified concurrently")
			} else if err := writeFileAtomic(s.plist, origPlistBytes, origPlistMode); err != nil {
				plistOK = false
				notes = append(notes, fmt.Sprintf("rollback failed to restore plist: %v", err))
			} else {
				notes = append(notes, "restored previous plist")
			}
		} else if curBytes, curInfo, err := readRegularFile(s.plist); err != nil || !os.SameFile(origPlistInfo, curInfo) || !bytes.Equal(curBytes, origPlistBytes) {
			plistReplaced = true
			plistOK = false
		}
		if stateRemoved && hadOrigState {
			// Whoever replaced the definition also reset the crash count for
			// it. The old count would stop their service from starting.
			if plistReplaced {
				notes = append(notes, "rollback skipped restoring crash state because the plist was replaced")
			} else if _, stErr := os.Lstat(statePath); !errors.Is(stErr, os.ErrNotExist) {
				notes = append(notes, "rollback skipped restoring crash state because a new file exists")
			} else if err := writeFileAtomic(statePath, origStateBytes, origStateMode); err != nil {
				notes = append(notes, fmt.Sprintf("rollback failed to restore crash state: %v", err))
			} else {
				notes = append(notes, "restored previous crash state")
			}
		}
		if bootedOut {
			switch {
			case !plistOK:
				notes = append(notes, "skipped reloading previous service because previous plist was not restored")
			case s.isDisabled():
				notes = append(notes, "skipped reloading previous service because service is disabled")
			default:
				if rOut, rErr := s.command("launchctl", "bootstrap", s.domain, s.plist); rErr != nil {
					notes = append(notes, fmt.Sprintf("rollback failed to reload previous service: %v: %s", rErr, bytes.TrimSpace(rOut)))
				} else {
					notes = append(notes, "reloaded previous service")
				}
			}
		}
		return notes
	}

	if needPlistWrite {
		if err := writeFileAtomic(s.plist, repairedBytes, origPlistMode); err != nil {
			return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: plist.Dir, Listen: plist.Listen, Detail: err.Error()})
		}
		plistWritten = true
		writtenPlistInfo, _ = os.Lstat(s.plist)
	}
	if needStateReset {
		if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			notes := rollback()
			detail := err.Error()
			if len(notes) > 0 {
				detail += " (" + strings.Join(notes, "; ") + ")"
			}
			return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: plist.Dir, Listen: plist.Listen, Detail: detail})
		}
		stateRemoved = true
	}

	// Only reload if the job was already loaded; otherwise leave it stopped so
	// repair does not unexpectedly start a stopped service.
	if !loaded {
		return s.formatAction(launchdActionResult{
			Action:  "repair",
			Result:  "repaired",
			State:   "stopped",
			Dir:     plist.Dir,
			Listen:  plist.Listen,
			Changes: changes,
			Detail:  "run \"vandra service start\" to start the service",
		}, nil)
	}

	// Re-check launchd right before bootout; if the job left the idle state
	// or disappeared, abort and roll back any file changes already made.
	reLoaded, _, reInfo, reOut, reErr := s.inspectPrint()
	if reErr != nil || !reLoaded || reInfo.pid > 0 || !isLaunchdIdleState(reInfo.state) {
		notes := rollback()
		var detail string
		switch {
		case reErr != nil:
			detail = fmt.Sprintf("launchctl print before reload: %v: %s", reErr, bytes.TrimSpace(reOut))
		case !reLoaded:
			detail = "service was unloaded before repair could reload it"
		default:
			detail = fmt.Sprintf("service state changed before repair could reload it; run \"%s\" first", s.stopCommand())
		}
		if len(notes) > 0 {
			detail += " (" + strings.Join(notes, "; ") + ")"
		}
		state := "stopped"
		if reErr != nil {
			state = "unknown"
		} else if reInfo.pid > 0 || reInfo.state == "running" {
			state = "running"
		}
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  state,
			PID:    reInfo.pid,
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: detail,
		})
	}

	// Never load a definition other than the one checked above. Stopping here
	// leaves the job that is already loaded alone.
	wantPlist := origPlistBytes
	if needPlistWrite {
		wantPlist = repairedBytes
	}
	if curBytes, _, err := readRegularFile(s.plist); err != nil || !bytes.Equal(curBytes, wantPlist) {
		notes := rollback()
		detail := "service definition changed before repair could reload it"
		if len(notes) > 0 {
			detail += " (" + strings.Join(notes, "; ") + ")"
		}
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: plist.Dir, Listen: plist.Listen, Detail: detail})
	}

	if out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel); err == nil {
		bootedOut = true
	} else if !isLaunchdNotLoaded(out) {
		notes := rollback()
		detail := fmt.Sprintf("launchctl bootout: %v: %s", err, bytes.TrimSpace(out))
		if len(notes) > 0 {
			detail += " (" + strings.Join(notes, "; ") + ")"
		}
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: plist.Dir, Listen: plist.Listen, Detail: detail})
	}

	if out, err := s.command("launchctl", "bootstrap", s.domain, s.plist); err != nil {
		disabledAfter := s.isDisabled()
		notes := rollback()
		suffix := ""
		if len(notes) > 0 {
			suffix = " (" + strings.Join(notes, "; ") + ")"
		}
		if disabledAfter {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "disabled",
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("launchctl bootstrap: service is disabled in System Settings > Login Items: %v: %s%s", err, bytes.TrimSpace(out), suffix),
			})
		}
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("launchctl bootstrap: %v: %s%s", err, bytes.TrimSpace(out), suffix),
		})
	}

	st := s.inspectStatus()
	res := actionFromStatus("repair", "repaired", st)
	res.Changes = changes
	return s.formatAction(res, nil)
}
