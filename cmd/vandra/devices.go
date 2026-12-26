package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

func runDevices(args []string) error {
	revoke := len(args) > 0 && args[0] == "revoke"
	name := "devices"
	if revoke {
		name += " revoke"
		args = args[1:]
	}
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	var plugin *string
	if revoke {
		plugin = fl.String("plugin", "", "revoke all devices admitted by this admission plugin")
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	if revoke {
		if *plugin != "" {
			if fl.NArg() != 0 {
				return errors.New("usage: vandra devices revoke [--dir DIR] --plugin <id>")
			}
			answer, err := node.Ask(*dir, "revoke-plugin "+*plugin)
			if err != nil {
				return err
			}
			fmt.Println(answer)
			return nil
		}
		if fl.NArg() != 1 {
			return errors.New("usage: vandra devices revoke [--dir DIR] <key prefix>")
		}
		answer, err := node.Ask(*dir, "revoke "+fl.Arg(0))
		if err != nil {
			return err
		}
		fmt.Println(answer)
		return nil
	}
	if fl.NArg() != 0 {
		return errors.New("usage: vandra devices [--dir DIR]")
	}
	answer, err := node.Ask(*dir, "devices")
	if err != nil {
		return err
	}
	var list []node.Device
	if err := json.Unmarshal([]byte(answer), &list); err != nil {
		return err
	}
	return printDevices(os.Stdout, list, time.Local)
}

// printDevices lists devices with their times in loc, to the minute.
func printDevices(out io.Writer, list []node.Device, loc *time.Location) error {
	at := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format("2006-01-02 15:04") }
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "KEY\tKIND\tNAME\tPAIRED\tLAST SEEN")
	for _, dev := range list {
		kind := "device"
		if dev.App {
			kind = "app"
		} else if dev.Temporary {
			kind = "temporary"
		}
		seen := "never"
		if dev.LastSeenMs != 0 {
			seen = at(dev.LastSeenMs)
		}
		_, _ = fmt.Fprintf(w, "%.12s\t%s\t%s\t%s\t%s\n", dev.Key, kind, dev.Name,
			at(dev.PairedMs), seen)
	}
	return w.Flush()
}
