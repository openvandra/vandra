package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Bowl42/vandra/internal/node"
)

func runNodes(args []string) error {
	remove := len(args) > 0 && args[0] == "remove"
	name := "nodes"
	if remove {
		name += " remove"
		args = args[1:]
	}
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	request := "nodes"
	if remove {
		if fl.NArg() != 1 {
			return errors.New("usage: vandra nodes remove [--dir DIR] <key prefix>")
		}
		request += " remove " + fl.Arg(0)
	} else if fl.NArg() != 0 {
		return errors.New("usage: vandra nodes [--dir DIR]")
	}
	answer, err := node.Ask(*dir, request)
	if err != nil {
		return err
	}
	if remove {
		fmt.Println(answer)
		return nil
	}
	var list []node.NodeOwner
	if err := json.Unmarshal([]byte(answer), &list); err != nil {
		return err
	}
	return printNodes(os.Stdout, list)
}

func printNodes(out io.Writer, list []node.NodeOwner) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "KEY\tNAME\tENDPOINTS\tSTATUS")
	for _, owner := range list {
		status := owner.Path
		if status == "direct" {
			status = "online"
		}
		if owner.Path == "relayed" && owner.Via != "" {
			status += " via " + owner.Via
		}
		if owner.RTTMs > 0 {
			status += fmt.Sprintf(" · %d ms", owner.RTTMs)
		}
		_, _ = fmt.Fprintf(w, "%.12s\t%s\t%s\t%s\n", owner.SigningKey, owner.Name, strings.Join(owner.Endpoints, ", "), status)
	}
	return w.Flush()
}
