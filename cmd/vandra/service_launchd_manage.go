package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/node"
)

type launchdActionResult struct {
	Action   string             `json:"action"`
	Result   string             `json:"result"`
	State    string             `json:"state"`
	PID      int                `json:"pid,omitempty"`
	Version  string             `json:"version,omitempty"`
	Dir      string             `json:"dir,omitempty"`
	Listen   string             `json:"listen,omitempty"`
	Runner   string             `json:"runner,omitempty"`
	Failures int                `json:"failures,omitempty"`
	Detail   string             `json:"detail,omitempty"`
	Changes  []string           `json:"changes,omitempty"`
	Activity *node.ActivityInfo `json:"activity,omitempty"`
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

func (s *launchdService) queryActivity(dir string) (node.ActivityInfo, error) {
	if s.probeActivity != nil {
		return s.probeActivity(dir)
	}
	return node.Activity(dir)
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

func (s *launchdService) start() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}

	plistBytes, plistErr := os.ReadFile(s.plist)
	hasPlist := plistErr == nil
	printOut, printErr := s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	loaded := printErr == nil
	info := parseLaunchdPrint(printOut)
	disabled := s.isDisabled()

	if !hasPlist && !loaded {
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
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "wrong directory",
			Detail: "service definition file is missing; run \"vandra service install\"",
		})
	}

	plist, err := parseLaunchdPlist(plistBytes)
	if err != nil || plist.Dir == "" {
		if disabled && info.state != "running" {
			return fail(launchdActionResult{
				Action: "start",
				Result: "refused",
				State:  "disabled",
				Detail: "disabled by macOS; enable in System Settings > Login Items",
			})
		}
		detail := "service definition is missing --dir; run \"vandra service repair\""
		if err != nil {
			detail = fmt.Sprintf("invalid service definition: %v; run \"vandra service repair\"", err)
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
		if st.State == "wrong directory" {
			return fail(actionFromStatus("start", "refused", st))
		}
		return s.formatAction(actionFromStatus("start", "already running", st), nil)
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

	runState, hasRunState := readLaunchdRunState(filepath.Join(s.logs, launchdStateFile))
	if hasRunState && runState.StoppedForFailures {
		detail := fmt.Sprintf("automatic restarts stopped after %d consecutive failures; inspect logs and run \"vandra service repair\"", runState.ConsecutiveFailures)
		if runState.LastFailureError != "" {
			detail = fmt.Sprintf("automatic restarts stopped after %d consecutive failures (%s); inspect logs and run \"vandra service repair\"", runState.ConsecutiveFailures, runState.LastFailureError)
		}
		return fail(launchdActionResult{
			Action:   "start",
			Result:   "refused",
			State:    "crash loop",
			Dir:      plist.Dir,
			Listen:   cmp.Or(plist.Listen, runState.Listen),
			Failures: runState.ConsecutiveFailures,
			Detail:   detail,
		})
	}

	if exeErr := s.checkExecutable(plist.Args[0]); exeErr != nil {
		return fail(launchdActionResult{
			Action: "start",
			Result: "refused",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("%v; run \"vandra service repair\" to update it", exeErr),
		})
	}

	listen := cmp.Or(plist.Listen, runState.Listen)
	if health, hErr := s.queryHealth(plist.Dir); hErr == nil {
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

	st := s.inspectStatus()
	switch st.State {
	case "disabled", "crash loop", "port conflict", "wrong directory":
		return fail(actionFromStatus("start", "failed", st))
	}
	return s.formatAction(actionFromStatus("start", "started", st), nil)
}

func (s *launchdService) stop() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}

	plistBytes, plistErr := os.ReadFile(s.plist)
	hasPlist := plistErr == nil
	printOut, printErr := s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	loaded := printErr == nil
	info := parseLaunchdPrint(printOut)

	if !hasPlist && !loaded {
		if plistErr != nil && !errors.Is(plistErr, os.ErrNotExist) {
			return fail(launchdActionResult{Action: "stop", Result: "failed", State: "wrong directory", Detail: plistErr.Error()})
		}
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
		if !hasPlist || plistParseErr != nil || plist.Dir == "" {
			detail := "cannot verify service directory"
			if plistParseErr != nil {
				detail = "invalid service definition: " + plistParseErr.Error()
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

	if !loaded {
		detail := ""
		if plist.Dir != "" {
			if health, err := s.queryHealth(plist.Dir); err == nil {
				detail = fmt.Sprintf("directory is currently used by %s (pid %d)", cmp.Or(health.Runner, "another Node"), health.PID)
			} else if errors.Is(err, node.ErrHealthUnsupported) {
				detail = "directory is currently used by an older Node without health check support"
			}
		}
		return s.formatAction(launchdActionResult{
			Action: "stop",
			Result: "already stopped",
			State:  "stopped",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: detail,
		}, nil)
	}

	running := info.state == "running" || info.pid > 0
	if !running && !s.force && plist.Dir != "" {
		if health, err := s.queryHealth(plist.Dir); (err == nil && health.Runner == node.RunnerService) || errors.Is(err, node.ErrHealthUnsupported) {
			running = true
		}
	}

	if running && !s.force {
		if plist.Dir == "" {
			return fail(launchdActionResult{
				Action: "stop",
				Result: "refused",
				State:  "running",
				PID:    info.pid,
				Detail: "cannot confirm whether tasks are running because service directory is unknown; pass --force to stop anyway",
			})
		}
		if health, err := s.queryHealth(plist.Dir); err == nil {
			if info.pid > 0 && health.PID > 0 && health.PID != info.pid {
				return fail(launchdActionResult{
					Action:  "stop",
					Result:  "refused",
					State:   "running",
					PID:     info.pid,
					Version: health.Version,
					Dir:     plist.Dir,
					Listen:  cmp.Or(health.Listen, plist.Listen),
					Runner:  health.Runner,
					Detail:  fmt.Sprintf("cannot confirm whether tasks are running because launchd pid %d does not match Node answering in %s (pid %d); pass --force to stop anyway", info.pid, plist.Dir, health.PID),
				})
			}
		}
		act, err := s.queryActivity(plist.Dir)
		if err != nil {
			reason := err.Error()
			if errors.Is(err, node.ErrActivityUnsupported) {
				reason = "running Node is an older build that does not report task status"
			}
			return fail(launchdActionResult{
				Action: "stop",
				Result: "refused",
				State:  "running",
				PID:    info.pid,
				Dir:    plist.Dir,
				Listen: plist.Listen,
				Detail: fmt.Sprintf("cannot confirm whether tasks are running (%s); pass --force to stop anyway", reason),
			})
		}
		if act.Busy() || !act.Known {
			var detail string
			switch {
			case act.Busy() && !act.Known:
				detail = fmt.Sprintf("cannot stop while work is running (%s) and task status is incomplete (%s); wait for work to finish or pass --force", act.Summary(), strings.Join(act.UnknownReasons, "; "))
			case act.Busy():
				detail = fmt.Sprintf("cannot stop while work is running: %s; wait for it to finish or pass --force", act.Summary())
			default:
				reasons := strings.Join(act.UnknownReasons, "; ")
				if reasons == "" {
					reasons = "task status could not be confirmed"
				}
				detail = fmt.Sprintf("cannot confirm whether tasks are running (%s); pass --force to stop anyway", reasons)
			}
			return fail(launchdActionResult{
				Action:   "stop",
				Result:   "refused",
				State:    "running",
				PID:      info.pid,
				Dir:      plist.Dir,
				Listen:   plist.Listen,
				Detail:   detail,
				Activity: &act,
			})
		}
	}

	// bootout unloads the job from the current login session so launchd will
	// not immediately relaunch it, while leaving the plist intact and enabled
	// so it starts again at next login unless uninstalled.
	if out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel); err != nil {
		if isLaunchdNotLoaded(out) {
			return s.formatAction(launchdActionResult{
				Action: "stop",
				Result: "already stopped",
				State:  "stopped",
				Dir:    plist.Dir,
				Listen: plist.Listen,
			}, nil)
		}
		return fail(launchdActionResult{
			Action: "stop",
			Result: "failed",
			State:  "running",
			PID:    info.pid,
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("launchctl bootout: %v: %s", err, bytes.TrimSpace(out)),
		})
	}

	detail := "service unloaded; it will start again at next login unless uninstalled"
	if s.force {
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

func (s *launchdService) repair() (string, error) {
	fail := func(res launchdActionResult) (string, error) {
		msg := res.Detail
		if msg == "" {
			msg = res.State
		}
		return s.formatAction(res, errors.New(msg))
	}

	printOut, printErr := s.command("launchctl", "print", s.domain+"/"+serviceLabel)
	loaded := printErr == nil
	info := parseLaunchdPrint(printOut)

	fi, statErr := os.Lstat(s.plist)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			if !loaded {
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
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "wrong directory", Detail: statErr.Error()})
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Detail: fmt.Sprintf("refusing to overwrite non-regular service definition at %s", s.plist),
		})
	}

	origPlistBytes, err := os.ReadFile(s.plist)
	if err != nil {
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "wrong directory", Detail: err.Error()})
	}

	plist, ownership := classifyLaunchdPlist(origPlistBytes)
	if ownership == plistUnrecognized {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Detail: fmt.Sprintf("refusing to overwrite unrecognized service definition at %s", s.plist),
		})
	}

	disabled := s.isDisabled()
	if disabled && info.state != "running" {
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
	origStateBytes, stateReadErr := os.ReadFile(statePath)
	hadOrigState := stateReadErr == nil
	if stateReadErr != nil && !errors.Is(stateReadErr, os.ErrNotExist) {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "stopped",
			Dir:    plist.Dir,
			Detail: fmt.Sprintf("cannot read crash-loop state %s: %v", statePath, stateReadErr),
		})
	}
	var runState launchdRunState
	stateCorrupt := false
	if hadOrigState {
		if json.Unmarshal(origStateBytes, &runState) != nil {
			stateCorrupt = true
		}
	}

	// Resolve and validate the target directory without modifying Node data.
	if plist.Dir != "" && s.expectedDir != "" && !sameResolvedPath(plist.Dir, s.expectedDir) {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Dir:    plist.Dir,
			Listen: plist.Listen,
			Detail: fmt.Sprintf("configured for %s, expected %s", plist.Dir, s.expectedDir),
		})
	}
	dir := plist.Dir
	if dir == "" {
		if s.expectedDir != "" && runState.Dir != "" && !sameResolvedPath(s.expectedDir, runState.Dir) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "wrong directory",
				Dir:    runState.Dir,
				Listen: runState.Listen,
				Detail: fmt.Sprintf("crash state recorded %s, expected %s", runState.Dir, s.expectedDir),
			})
		}
		dir = cmp.Or(s.expectedDir, runState.Dir)
		if dir == "" {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "wrong directory",
				Detail: "service definition is corrupted and its data directory could not be determined; pass --dir DIR or run \"vandra service install\"",
			})
		}
	}
	if dirErr := checkServiceDir(dir); dirErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "refused",
			State:  "wrong directory",
			Dir:    dir,
			Listen: cmp.Or(plist.Listen, runState.Listen),
			Detail: dirErr.Error(),
		})
	}

	if exeErr := s.checkExecutable(s.exe); exeErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "stopped",
			Dir:    dir,
			Detail: exeErr.Error(),
		})
	}

	defaultLogPath := filepath.Join(s.logs, "node.log")
	repairedArgs, argsChanged, argsErr := recoverLaunchdNodeArgs(plist.Args, dir, runState.Listen, defaultLogPath)
	if argsErr != nil {
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "wrong directory",
			Dir:    dir,
			Detail: fmt.Sprintf("cannot reconstruct valid service arguments: %v", argsErr),
		})
	}
	targetListen := cmp.Or(scanNodeFlags(repairedArgs[1:]).listen, runState.Listen)

	var changes []string
	needPlistWrite := false
	needStateReset := false
	needReload := false

	if ownership == plistOwnedBroken {
		needPlistWrite = true
		changes = append(changes, "rebuilt corrupted service definition")
	} else if argsChanged {
		needPlistWrite = true
		changes = append(changes, "repaired service arguments")
	}

	if len(plist.Args) == 0 || !sameResolvedPath(plist.Args[0], s.exe) || s.checkExecutable(plist.Args[0]) != nil {
		needPlistWrite = true
		changes = append(changes, "updated executable path")
	}

	wantStdErr := filepath.Join(s.logs, "launchd.log")
	if ownership == plistOwnedValid {
		if !plist.HasServiceMarker || !plist.RunAtLoad || !plist.KeepAliveOnFail ||
			plist.ThrottleInterval != 10 || !sameResolvedPath(plist.StdErrPath, wantStdErr) {
			needPlistWrite = true
			changes = append(changes, "updated service definition settings")
		}
	}

	if hadOrigState {
		needStateReset = true
		if stateCorrupt {
			changes = append(changes, "removed corrupted crash-loop state")
		} else {
			changes = append(changes, "reset crash-loop failure counter")
		}
	} else if loaded && info.hasExit && info.lastExit != 0 && info.runs >= 2 && info.state != "running" {
		needReload = true
		changes = append(changes, "reloaded service after repeated crashes")
	}

	if !needPlistWrite && !needStateReset && !needReload {
		st := s.inspectStatus()
		return s.formatAction(actionFromStatus("repair", "unchanged", st), nil)
	}

	// When the service is not already running, do not reload into an obvious
	// directory-owner or port conflict that would immediately fail again.
	serviceRunning := loaded && info.state == "running" && info.pid > 0
	if !serviceRunning {
		if health, hErr := s.queryHealth(dir); hErr == nil {
			return fail(launchdActionResult{
				Action:  "repair",
				Result:  "refused",
				State:   "stopped",
				Dir:     dir,
				Listen:  targetListen,
				PID:     health.PID,
				Version: health.Version,
				Runner:  health.Runner,
				Detail:  fmt.Sprintf("directory is currently used by %s (pid %d)", cmp.Or(health.Runner, "another Node"), health.PID),
			})
		} else if errors.Is(hErr, node.ErrHealthUnsupported) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "stopped",
				Dir:    dir,
				Listen: targetListen,
				Runner: "unknown",
				Detail: "directory is currently used by an older Node without health check support",
			})
		}
		if targetListen != "" && s.probePort != nil && s.probePort(targetListen) {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "refused",
				State:  "port conflict",
				Dir:    dir,
				Listen: targetListen,
				Detail: fmt.Sprintf("address %s is already in use", targetListen),
			})
		}
	}

	var repairedBytes []byte
	if needPlistWrite {
		candidate := *s
		svcCopy := *s.service
		svcCopy.args = repairedArgs
		svcCopy.env = repairLaunchdEnv(plist.Env, serviceEnv(os.Getenv))
		candidate.service = &svcCopy
		if err := candidate.validateArgs(); err != nil {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "wrong directory",
				Dir:    dir,
				Detail: err.Error(),
			})
		}
		repairedBytes = candidate.definition()
		if _, err := parseLaunchdPlist(repairedBytes); err != nil {
			return fail(launchdActionResult{
				Action: "repair",
				Result: "failed",
				State:  "wrong directory",
				Dir:    dir,
				Detail: fmt.Sprintf("invalid repaired service definition: %v", err),
			})
		}
	}

	if err := os.MkdirAll(s.logs, 0o700); err != nil {
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: dir, Detail: err.Error()})
	}
	if err := ensurePrivateFile(wantStdErr); err != nil {
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: dir, Detail: err.Error()})
	}

	plistWritten := false
	stateRemoved := false
	wasLoaded := false

	rollback := func() []string {
		var notes []string
		if plistWritten {
			if err := writeFileAtomic(s.plist, origPlistBytes, 0o644); err != nil {
				notes = append(notes, fmt.Sprintf("rollback failed to restore plist: %v", err))
			} else {
				notes = append(notes, "restored previous plist")
			}
		}
		if stateRemoved && hadOrigState {
			if err := writeFileAtomic(statePath, origStateBytes, 0o600); err != nil {
				notes = append(notes, fmt.Sprintf("rollback failed to restore crash state: %v", err))
			} else {
				notes = append(notes, "restored previous crash state")
			}
		}
		if wasLoaded && ownership == plistOwnedValid && !s.isDisabled() {
			if rOut, rErr := s.command("launchctl", "bootstrap", s.domain, s.plist); rErr != nil {
				notes = append(notes, fmt.Sprintf("failed to reload previous service: %v: %s", rErr, bytes.TrimSpace(rOut)))
			} else {
				notes = append(notes, "reloaded previous service")
			}
		}
		return notes
	}

	if needPlistWrite {
		if err := writeFileAtomic(s.plist, repairedBytes, 0o644); err != nil {
			return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: dir, Detail: err.Error()})
		}
		plistWritten = true
	}
	if needStateReset {
		if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			notes := rollback()
			detail := err.Error()
			if len(notes) > 0 {
				detail += " (" + strings.Join(notes, "; ") + ")"
			}
			return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: dir, Detail: detail})
		}
		stateRemoved = true
	}

	if out, err := s.command("launchctl", "bootout", s.domain+"/"+serviceLabel); err == nil {
		wasLoaded = true
	} else if !isLaunchdNotLoaded(out) {
		notes := rollback()
		detail := fmt.Sprintf("launchctl bootout: %v: %s", err, bytes.TrimSpace(out))
		if len(notes) > 0 {
			detail += " (" + strings.Join(notes, "; ") + ")"
		}
		return fail(launchdActionResult{Action: "repair", Result: "failed", State: "stopped", Dir: dir, Listen: targetListen, Detail: detail})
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
				Dir:    dir,
				Listen: targetListen,
				Detail: fmt.Sprintf("launchctl bootstrap: service is disabled in System Settings > Login Items: %v: %s%s", err, bytes.TrimSpace(out), suffix),
			})
		}
		return fail(launchdActionResult{
			Action: "repair",
			Result: "failed",
			State:  "stopped",
			Dir:    dir,
			Listen: targetListen,
			Detail: fmt.Sprintf("launchctl bootstrap: %v: %s%s", err, bytes.TrimSpace(out), suffix),
		})
	}

	st := s.inspectStatus()
	res := actionFromStatus("repair", "repaired", st)
	res.Changes = changes
	return s.formatAction(res, nil)
}
