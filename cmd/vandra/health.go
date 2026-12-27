package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/openvandra/vandra/internal/node"
)

type healthReport struct {
	Running bool   `json:"running"`
	Status  string `json:"status"`
	Runner  string `json:"runner,omitempty"`
	Service string `json:"service,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Version string `json:"version,omitempty"`
	Built   int64  `json:"built,omitempty"`
	Dir     string `json:"dir"`
	Listen  string `json:"listen,omitempty"`
	Node    string `json:"node,omitempty"`
	Network string `json:"network,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

func runHealth(args []string) error {
	return checkHealth(os.Stdout, args, node.Health)
}

func checkHealth(out io.Writer, args []string, probe func(string) (node.HealthInfo, error)) error {
	fl := flag.NewFlagSet("health", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	asJSON := fl.Bool("json", false, "print the report as JSON")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("usage: vandra health [--dir DIR] [--json]")
	}
	info, err := probe(*dir)
	var report healthReport
	var retErr error
	switch {
	case err == nil:
		report = healthReport{
			Running: true,
			Status:  "running",
			Runner:  info.Runner,
			Service: info.Service,
			PID:     info.PID,
			Version: info.Version,
			Built:   info.Built,
			Dir:     info.Dir,
			Listen:  info.Listen,
			Node:    info.Node,
			Network: info.Network,
		}
		if report.Dir == "" {
			report.Dir = *dir
		}
	case errors.Is(err, node.ErrHealthUnsupported):
		report = healthReport{
			Running: true,
			Status:  "running",
			Runner:  "unknown",
			Dir:     info.Dir,
			Detail:  "older Node without health check support",
		}
		if report.Dir == "" {
			report.Dir = *dir
		}
	default:
		report = healthReport{
			Running: false,
			Status:  "not running",
			Dir:     *dir,
			Detail:  err.Error(),
		}
		retErr = &exitError{status: 1, err: fmt.Errorf("no Node is running in %s", *dir)}
	}
	if *asJSON {
		b, mErr := json.Marshal(report)
		if mErr != nil {
			return mErr
		}
		if _, wErr := fmt.Fprintln(out, string(b)); wErr != nil {
			return wErr
		}
		return retErr
	}
	if err := writeHealthText(out, report); err != nil {
		return err
	}
	return retErr
}

func writeHealthText(out io.Writer, r healthReport) error {
	if _, err := fmt.Fprintf(out, "status: %s\n", r.Status); err != nil {
		return err
	}
	if r.Running {
		runner := r.Runner
		if runner == "" {
			runner = "unknown"
		}
		if r.Service != "" {
			runner += " (" + r.Service + ")"
		}
		if r.Detail != "" && r.Runner == "unknown" {
			runner += " (" + r.Detail + ")"
		}
		if _, err := fmt.Fprintf(out, "runner: %s\n", runner); err != nil {
			return err
		}
		if r.PID > 0 {
			if _, err := fmt.Fprintf(out, "pid: %d\n", r.PID); err != nil {
				return err
			}
		}
		if r.Version != "" {
			if _, err := fmt.Fprintf(out, "version: %s\n", r.Version); err != nil {
				return err
			}
		}
		if r.Listen != "" {
			if _, err := fmt.Fprintf(out, "listen: %s\n", r.Listen); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintf(out, "dir: %s\n", r.Dir)
	return err
}

func nodeRunner(tethered bool, marker string) (runner, serviceName string) {
	switch marker {
	case "launchd", "systemd", "schtasks":
		return node.RunnerService, marker
	}
	if tethered {
		return node.RunnerApp, ""
	}
	return node.RunnerManual, ""
}
