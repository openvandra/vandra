package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/node"
)

func runNetcheck(args []string) error {
	fl := flag.NewFlagSet("netcheck", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	asJSON := fl.Bool("json", false, "print the report as JSON")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("usage: vandra netcheck [--dir DIR] [--json]")
	}
	answer, err := node.Ask(*dir, "netcheck")
	if err != nil {
		return err
	}
	if *asJSON {
		fmt.Println(answer)
		return nil
	}
	var report keywire.NetReport
	if err := json.Unmarshal([]byte(answer), &report); err != nil {
		return err
	}
	return printNetReport(os.Stdout, report)
}

func printNetReport(out io.Writer, report keywire.NetReport) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "STUN SERVER\tIPV4\tIPV6\tRTT")
	for _, r := range report.Servers {
		rtt := "-"
		if r.RTTMs > 0 {
			rtt = fmt.Sprintf("%d ms", r.RTTMs)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Server, orDash(r.IPv4), orDash(r.IPv6), rtt)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	switch {
	case len(report.Servers) == 0:
		_, _ = fmt.Fprintln(out, "\nNo STUN server to ask: add a Relay to learn this Node's address beyond its NAT.")
	case report.PortsVary == nil:
		_, _ = fmt.Fprintln(out, "\nNAT: unknown; two STUN servers that answer tell whether it keeps one port for every destination.")
	case *report.PortsVary:
		_, _ = fmt.Fprintln(out, "\nNAT: gives each destination its own port; peers reach this Node directly only through a forwarded port or when easy to reach themselves.")
	default:
		_, _ = fmt.Fprintln(out, "\nNAT: keeps one port for every destination.")
	}
	if report.PortMap != "" {
		_, _ = fmt.Fprintf(out, "Port forwarding: %s\n", report.PortMap)
	} else {
		_, _ = fmt.Fprintf(out, "Port forwarding: none (%s)\n", report.PortMapError)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
