package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node"
)

func (o nodeOptions) relayConfig() (*[]string, error) {
	if o.relays == nil || len(*o.relays) == 0 {
		return nil, nil
	}
	urls, err := node.ValidateRelays([]string(*o.relays))
	if err != nil {
		return nil, err
	}
	return &urls, nil
}

// runRelays lists or changes the Network's relays through the running Node.
func runRelays(args []string) error {
	verb, operands := "", 0
	if len(args) > 0 {
		switch args[0] {
		case "add", "remove":
			verb, operands, args = args[0], 1, args[1:]
		case "allow", "disallow":
			verb, operands, args = args[0], 2, args[1:]
		}
	}
	fl := flag.NewFlagSet("relays", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	request := "relays"
	switch {
	case verb == "" && fl.NArg() == 0:
	case verb != "" && fl.NArg() == operands:
		// Normalized as the Node keeps its list, so the same relay matches.
		urls, err := node.ValidateRelays(fl.Args()[:1])
		if err != nil {
			return err
		}
		request += " " + verb + " " + urls[0]
		if operands == 2 {
			request += " " + strings.ToLower(fl.Arg(1))
		}
	default:
		return errors.New("usage: vandra relays [add|remove <url> | allow|disallow <url> <network>] [--dir DIR]")
	}
	answer, err := node.Ask(*dir, request)
	if err != nil {
		return err
	}
	if verb != "" {
		fmt.Println(answer)
		return nil
	}
	var relays []app.RelayStatus
	if err := json.Unmarshal([]byte(answer), &relays); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, r := range relays {
		state := "down"
		if r.Connected {
			state = fmt.Sprintf("up · %d ms", r.RTTMs)
		}
		if r.Error != "" {
			state += " · " + r.Error
		}
		kind := ""
		if r.Cloudflare {
			kind = "cloudflare"
		}
		short := make([]string, len(r.Networks))
		for i, n := range r.Networks {
			short[i] = n[:min(len(n), 12)]
		}
		if len(short) > 0 {
			kind += " +" + strings.Join(short, ",")
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", r.Host, kind, state)
	}
	return w.Flush()
}
