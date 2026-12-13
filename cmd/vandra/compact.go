package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
)

func runCompact(name string, args []string, out io.Writer) error {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	node, token := apiFlags(f)
	var session, priority, instructions string
	if name == "compact" {
		f.StringVar(&priority, "priority", "normal", "normal or urgent")
		f.StringVar(&instructions, "instructions", "", "guidance for compaction")
	} else {
		f.StringVar(&session, "session", "", "session id or URI (default: Node policy)")
	}
	var pos []string
	for {
		if err := f.Parse(args); err != nil {
			return err
		}
		if f.NArg() == 0 {
			break
		}
		pos = append(pos, f.Arg(0))
		args = f.Args()[1:]
	}
	if len(pos) > 1 {
		return errors.New("expected at most one argument")
	}
	method := "node.compactPolicy"
	m := map[string]any{}
	switch {
	case name == "compact":
		if len(pos) != 1 || (priority != "normal" && priority != "urgent") {
			return errors.New("usage: vandra compact [--priority normal|urgent] SESSION")
		}
		method = "session.compact"
		m["session"], m["priority"], m["instructions"] = pos[0], priority, instructions
	case session != "":
		if len(pos) == 0 {
			method = "session.compactPolicy"
		} else {
			method = "session.update"
			m["compactPriority"] = pos[0]
		}
		m["session"] = session
	case len(pos) > 0:
		if pos[0] != "on" && pos[0] != "off" {
			return errors.New("the Node policy must be on or off")
		}
		m["enabled"] = pos[0] == "on"
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return runAPI([]string{"--node", *node, "--token", *token, method, string(b)}, nil, out)
}
