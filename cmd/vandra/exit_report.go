package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"github.com/openvandra/vandra/internal/node"
)

func runExitReport(command string, args []string, out io.Writer) error {
	fl := flag.NewFlagSet("exit "+command, flag.ContinueOnError)
	dir := fl.String("dir", defaultExitDir(), "directory of the running Exit")
	asJSON := fl.Bool("json", false, "print JSON with decimal strings for 64-bit counters and timestamps")
	var id string
	if command == "grants" {
		fl.Func("id", "show only the grant with this full hexadecimal id", func(value string) error {
			if len(value) != 32 {
				return errors.New("expected a 32-digit hexadecimal grant id")
			}
			if _, err := hex.DecodeString(value); err != nil {
				return errors.New("expected a hexadecimal grant id")
			}
			id = strings.ToLower(value)
			return nil
		})
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	status := command == "status"
	var rows []exitAgentStatus
	if status {
		answer, err := node.AskExit(*dir, `{"Command":"status"}`)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(answer), &rows); err != nil {
			return err
		}
	}
	answer, err := node.AskExit(*dir, `{"Command":"grants"}`)
	if err != nil {
		return err
	}
	var grants []*apppb.ExitGrant
	if err := json.Unmarshal([]byte(answer), &grants); err != nil {
		return err
	}
	if id != "" {
		i := slices.IndexFunc(grants, func(g *apppb.ExitGrant) bool { return hex.EncodeToString(g.Id) == id })
		if i < 0 {
			return errors.New("no such Exit grant")
		}
		grants = grants[i : i+1]
	}
	now := time.Now().UnixMilli()
	if *asJSON {
		if status {
			return writeExitStatusJSON(out, rows, grants)
		}
		return writeExitGrantsJSON(out, grants, now)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if status {
		for _, r := range rows {
			state := r.State
			if r.NoModels {
				state += " · lists no models, so guests cannot name one"
			}
			if r.StoragePending {
				state += " · protected storage not checked yet"
			}
			if r.PlaintextFallback {
				state += " · protected storage unavailable: borrowed turns may persist in plaintext"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\n", r.Agent, state)
		}
		_, _ = fmt.Fprintln(w, cacheRewriteLine(grants))
	} else {
		_, _ = fmt.Fprintln(w, "ID\tLABEL\tENTRIES\tTURNS\tINPUT\tOUTPUT\tEXPIRES\tSTATE")
		for _, g := range grants {
			state := grantState(g, now)
			names := []string{}
			for _, e := range g.Entries {
				entry := e.Agent
				if e.Provider != "" {
					entry += ":" + e.Provider
				}
				names = append(names, entry)
			}
			expires := "never"
			if g.ExpiresMs != exit.NoExpiry {
				expires = time.UnixMilli(g.ExpiresMs).UTC().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(w, "%x\t%s\t%s\t%d\t%d\t%d\t%s\t%s\n", g.Id, g.Label, strings.Join(names, ","), g.Turns, g.InputTokens, g.OutputTokens, expires, state)
		}
	}
	return w.Flush()
}

func grantState(g *apppb.ExitGrant, now int64) string {
	switch {
	case g.Revoked:
		return "revoked"
	case now >= g.ExpiresMs:
		return "expired"
	case len(g.Caller) > 0:
		return "active"
	default:
		return "offered"
	}
}
