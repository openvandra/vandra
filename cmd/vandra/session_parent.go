package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
)

func runSessionParent(args []string, out io.Writer) error {
	f := flag.NewFlagSet("session-parent", flag.ContinueOnError)
	node, token := apiFlags(f)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 2 || f.Arg(0) == "" || f.Arg(1) == "" {
		return errors.New("usage: vandra session-parent [--node URL] SESSION PARENT_URI|root")
	}
	parent := f.Arg(1)
	if parent == "root" {
		parent = ""
	}
	body, err := json.Marshal(map[string]string{"session": f.Arg(0), "parent": parent})
	if err != nil {
		return err
	}
	return runAPI([]string{"--node", *node, "--token", *token, "session.update", string(body)}, nil, out)
}
