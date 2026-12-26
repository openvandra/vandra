package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/openvandra/vandra/internal/node"
)

const endpointUsage = "usage: vandra endpoint add|remove <url> | list [--dir DIR]"

const endpointHelp = endpointUsage + `
Endpoints are where other Nodes of this network can reach this Node.
HTTPS and LAN addresses are published automatically when those are on.
Nodes reach each other over the local network only while LAN serving is on.`

func runEndpoint(args []string) error { return endpointCommand(args, os.Stdout) }

func endpointCommand(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(endpointUsage)
	}
	action := args[0]
	if action == "--help" || action == "-h" {
		_, _ = fmt.Fprintln(out, endpointHelp)
		return flag.ErrHelp
	}
	if action != "add" && action != "remove" && action != "list" {
		return errors.New(endpointUsage)
	}
	// Accept --dir before or after the URL, matching the command's help.
	var flags, positional []string
	for i := 1; i < len(args); i++ {
		if args[i] == "--dir" && i+1 < len(args) {
			flags = append(flags, args[i], args[i+1])
			i++
		} else if strings.HasPrefix(args[i], "--dir=") {
			flags = append(flags, args[i])
		} else {
			positional = append(positional, args[i])
		}
	}
	fl := flag.NewFlagSet("endpoint "+action, flag.ContinueOnError)
	fl.SetOutput(out)
	fl.Usage = func() { _, _ = fmt.Fprintln(out, endpointHelp) }
	dir := fl.String("dir", defaultDir(), "directory for the Node's identity and state")
	if err := fl.Parse(append(flags, positional...)); err != nil {
		return err
	}
	switch action {
	case "add", "remove":
		if fl.NArg() != 1 {
			return errors.New(endpointUsage)
		}
		if action == "add" {
			return node.AddEndpoint(*dir, fl.Arg(0))
		}
		return node.RemoveEndpoint(*dir, fl.Arg(0))
	default:
		if fl.NArg() != 0 {
			return errors.New(endpointUsage)
		}
		endpoints, err := node.Endpoints(*dir)
		if err != nil {
			return err
		}
		for _, endpoint := range endpoints {
			if _, err := fmt.Fprintln(out, endpoint); err != nil {
				return err
			}
		}
		return nil
	}
}
