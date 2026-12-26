package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/exit"
	"github.com/openvandra/vandra/internal/node"
)

const exitsUsage = "usage: vandra exits [--dir DIR] | exits add [--dir DIR] [--address IP:PORT ...] <offer code or -> | exits remove [--dir DIR] <id prefix>"

// runExits lists, adds or removes the Exits this Network borrows, through
// the running Node, as Settings does.
func runExits(args []string, in io.Reader, out io.Writer) error {
	verb := ""
	if len(args) > 0 && (args[0] == "add" || args[0] == "remove") {
		verb, args = args[0], args[1:]
	}
	fl := flag.NewFlagSet("exits", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	var addresses stringFlags
	if verb == "add" {
		fl.Var(&addresses, "address", "a local IP:port the Exit may be dialled at (repeatable)")
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	switch {
	case verb == "" && fl.NArg() == 0:
		answer, err := node.Ask(*dir, "exits")
		if err != nil {
			return err
		}
		var list []app.ExitInfo
		if err := json.Unmarshal([]byte(answer), &list); err != nil {
			return err
		}
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		for _, e := range list {
			printExit(w, e)
		}
		return w.Flush()
	case verb == "add" && fl.NArg() == 1:
		code := fl.Arg(0)
		if code == "-" {
			// Past the longest code the Node takes, it is refused anyway.
			b, err := io.ReadAll(io.LimitReader(in, exit.MaxOfferCode+64))
			if err != nil {
				return err
			}
			code = string(b)
		}
		request, err := json.Marshal(app.NewExit{Code: strings.TrimSpace(code), Addresses: addresses})
		if err != nil {
			return err
		}
		answer, err := node.Ask(*dir, "exits add "+string(request))
		if err != nil {
			return err
		}
		var e app.ExitInfo
		if err := json.Unmarshal([]byte(answer), &e); err != nil {
			return err
		}
		_, _ = fmt.Fprint(out, "added ")
		printExit(out, e)
		return nil
	case verb == "remove" && fl.NArg() == 1:
		answer, err := node.Ask(*dir, "exits remove "+strings.ToLower(fl.Arg(0)))
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, answer)
		return nil
	}
	return errors.New(exitsUsage)
}

func printExit(w io.Writer, e app.ExitInfo) {
	state := e.State
	if e.Via != "" {
		state += " via " + e.Via
	}
	switch {
	case e.ExpiresMs == exit.NoExpiry:
	case e.ExpiresMs > 0:
		state += " · until " + time.UnixMilli(e.ExpiresMs).Format(time.DateTime)
	}
	// The name and entries are the lender's words.
	_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", printable(e.Name), e.ID[:min(len(e.ID), 12)], printable(state), printable(strings.Join(e.Entries, ", ")))
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}
