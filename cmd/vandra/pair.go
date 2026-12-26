package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/node"
)

func pairRequest(args []string) (dir, request string, err error) {
	action := ""
	if len(args) > 0 && (args[0] == "allow" || args[0] == "deny") {
		action, args = args[0], args[1:]
	}
	fl := flag.NewFlagSet("pair", flag.ContinueOnError)
	path := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return "", "", err
	}
	if action == "" && fl.NArg() == 0 {
		return *path, "pair", nil
	}
	if action != "" && fl.NArg() == 1 {
		code := fl.Arg(0)
		valid := len(code) == 6
		for i := range code {
			valid = valid && code[i] >= '0' && code[i] <= '9'
		}
		if valid {
			return *path, "pairing " + action + " " + code, nil
		}
	}
	return "", "", errors.New("usage: vandra pair [allow|deny] [--dir DIR] <6-digit code for allow|deny>")
}

func runPair(args []string) error {
	dir, request, err := pairRequest(args)
	if err != nil {
		return err
	}
	answer, err := node.Ask(dir, request)
	if err != nil {
		return apiclient.LocalNetworkError(err, false)
	}
	if request == "pair" {
		return printInvite(os.Stdout, answer)
	} else {
		fmt.Println(answer)
	}
	return nil
}

// printInvite prints the links the Node answers and, after them, the code
// to type on a relay's page if it gave one ("code:" and the code).
func printInvite(out io.Writer, answer string) error {
	var links []string
	reach := ""
	for _, field := range strings.Fields(answer) {
		if code, ok := strings.CutPrefix(field, "code:"); ok {
			reach = code
		} else {
			links = append(links, field)
		}
	}
	_, err := fmt.Fprintf(out, "Open one of these within 10 minutes in the browser to pair, once:\n  %s\n",
		strings.Join(links, "\n  "))
	if err == nil && len(reach) == 8 {
		_, err = fmt.Fprintf(out, "Or type %s-%s on your relay's page.\n", reach[:4], reach[4:])
	}
	return err
}
