package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strconv"
)

func runCompact(name string, args []string, out io.Writer) error {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	node, token := apiFlags(f)
	var page uint
	var session, priority, instructions, threshold string
	if name == "compact" {
		f.StringVar(&priority, "priority", "normal", "normal or urgent")
		f.StringVar(&instructions, "instructions", "", "guidance for compaction")
	} else {
		f.UintVar(&page, "page", 0, "older history page from previousPage (session read only)")
		f.StringVar(&threshold, "threshold", "", "automatic compaction token threshold, off, or inherit (session only)")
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
	var pageSet, thresholdSet bool
	f.Visit(func(o *flag.Flag) {
		switch o.Name {
		case "page":
			pageSet = true
		case "threshold":
			thresholdSet = true
		}
	})
	method := "node.compactPolicy"
	m := map[string]any{}
	switch {
	case pageSet:
		if page > 1<<32-1 || session == "" || len(pos) > 0 || thresholdSet {
			return errors.New("--page requires a session policy read")
		}
		method = "session.compactPolicy"
		m["session"], m["page"] = session, page
	case thresholdSet:
		if len(pos) > 0 {
			return errors.New("set the threshold separately from urgent promotion")
		}
		if session != "" {
			method = "session.update"
			m["session"] = session
		}
		switch {
		case threshold == "inherit" && session != "":
			m["compactThreshold"] = -1
		case threshold == "off":
			m["compactThreshold"] = 0
		default:
			n, err := strconv.Atoi(threshold)
			if err != nil || n < 0 || n > 1000000 {
				return errors.New("expected 0 to 1000000 tokens, off, or inherit (session only)")
			}
			m["compactThreshold"] = n
		}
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
