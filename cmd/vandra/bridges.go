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

func runBridges(args []string) error {
	add := len(args) > 0 && args[0] == "add"
	if add {
		args = args[1:]
	}
	fl := flag.NewFlagSet("bridges", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	request := "bridges"
	switch {
	case !add && fl.NArg() == 0:
	case add && (fl.NArg() == 2 || fl.NArg() == 3):
		request += " add " + strings.Join(fl.Args(), " ")
	default:
		return errors.New("usage: vandra bridges [add <node> <agent> [<provider id>]] [--dir DIR]")
	}
	answer, err := node.Ask(*dir, request)
	if err != nil {
		return err
	}
	if add {
		fmt.Println(answer)
		return nil
	}
	var bridges []app.BridgeInfo
	if err := json.Unmarshal([]byte(answer), &bridges); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, r := range bridges {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%.12s\t%s\t%s\n", r.ID, r.Name, r.Node, r.Engine, r.EngineProvider)
	}
	return w.Flush()
}
