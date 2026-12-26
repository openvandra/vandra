package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/node"
)

const pluginUsage = `a command sent again under the same --op runs once and is answered as it
was the first time; without one, an op is drawn and printed first, for a
retry after a lost answer.

usage:
  vandra plugin op <op> [--node N] [--ack]
  vandra plugin list [--dir DIR] [--json]
  vandra plugin info|stats [--dir DIR] <id>
  vandra plugin enable|restart|retry [--dir DIR] [--op OP] <id>
  vandra plugin disable [--dir DIR] [--op OP] [--confirm "stops <kind>"] <id>
  vandra plugin grant [--dir DIR] [--op OP] [--scope network|node=ID|project=ID|session=ID]
                      [--for D] [--permanent] [--max-age D] [--after NODE=N,...]
                      [--confirm TEXT] <id> <permission>
  vandra plugin revoke [--dir DIR] [--op OP] [--generation HEX] <id> <permission>
  vandra plugin check [--prompt TEXT] [--timeout D] [--cwd DIR] [--dir DIR] [--] <command> [args]

check runs three turns of the agent plugin that command runs, with no Node,
and says what a Node could not work with. The turns are real: they cost what
the agent's turns cost`

// confirmSuffix names the call confirming a grant, under the grant's op:
// the same op would be answered with the first call's answer.
const confirmSuffix = "-confirm"

// localCall is one call of the Node's API through its control socket,
// under op when set.
type localCall func(name, op string, body []byte) ([]byte, error)

// runPlugin is vandra plugin: the Network's plugins, managed from this
// machine's Node as the person at the machine.
func runPlugin(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(pluginUsage)
	}
	sub, args := args[0], args[1:]
	if sub == "check" {
		return checkPlugin(args, stdout)
	}
	fl := flag.NewFlagSet("plugin "+sub, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	call := func(name, op string, body []byte) ([]byte, error) { return node.CallOp(*dir, name, op, body) }
	return pluginSubcommand(sub, fl, args, call, bufio.NewReader(stdin), stdout, stderr)
}

func pluginSubcommand(sub string, fl *flag.FlagSet, args []string, call localCall, in *bufio.Reader, out, errOut io.Writer) error {
	asJSON := fl.Bool("json", false, "print the answer as JSON")
	confirm := fl.String("confirm", "", `what to type, instead of being asked: the plugin's id, "<id> permanent", or "stops <kind>"`)
	scope := fl.String("scope", "network", "network, node=ID, project=ID or session=ID")
	life := fl.Duration("for", 0, "how long an elevated or critical grant lasts (critical: at most a day, the default)")
	permanent := fl.Bool("permanent", false, "a critical grant with no expiry; type \"<id> permanent\" to confirm it")
	maxAge := fl.Duration("max-age", 0, "how stale the Network's policy may be when a stale grant is used")
	after := fl.String("after", "", "the revokes the grant supersedes, as NODE=N,...")
	generation := fl.String("generation", "", "the instance generation, in hex; the active one if empty")
	op := fl.String("op", "", "the command's id, the same when it is sent again; drawn and printed if empty")
	node := fl.String("node", "", "owning Node")
	ack := fl.Bool("ack", false, "acknowledge an unknown outcome")
	if sub == "op" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		args = append(args[1:], args[0])
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	argv := fl.Args()
	switch sub {
	case "op":
		if len(argv) != 1 || *op != "" {
			return errors.New(pluginUsage)
		}
		answer, err := callJSON(call, "plugin.op", "", map[string]any{"op": argv[0], "node": *node, "ack": *ack})
		if err != nil {
			return err
		}
		return printAnswer(out, answer)
	case "list", "info", "stats":
		if *op != "" {
			return errors.New("--op names a command; " + sub + " changes nothing")
		}
	case "enable", "disable", "restart", "retry", "grant", "revoke":
		if *op == "" {
			*op = drawOp()
			_, _ = fmt.Fprintln(errOut, "op "+*op)
		}
		// The grant's confirmation goes under an op of its own, derived
		// from this one: it must fit too.
		limit := 64
		if sub == "grant" {
			limit -= len(confirmSuffix)
		}
		if len(*op) > limit {
			return fmt.Errorf("--op is at most %d characters", limit)
		}
	}
	one := func(name string, body map[string]any) error {
		if len(argv) != 1 {
			return errors.New(pluginUsage)
		}
		body["instance"] = argv[0]
		answer, err := callJSON(call, name, *op, body)
		if err != nil {
			return err
		}
		return printAnswer(out, answer)
	}
	switch sub {
	case "list":
		if len(argv) != 0 {
			return errors.New(pluginUsage)
		}
		answer, err := callJSON(call, "plugin.list", "", map[string]any{})
		if err != nil {
			return err
		}
		if *asJSON {
			return printAnswer(out, answer)
		}
		return printPlugins(out, answer)
	case "info", "stats", "enable", "restart", "retry":
		return one("plugin."+sub, map[string]any{})
	case "disable":
		return one("plugin.disable", map[string]any{"confirm": *confirm})
	case "revoke":
		if len(argv) != 2 {
			return errors.New(pluginUsage)
		}
		argv = argv[:1]
		return one("plugin.revoke", map[string]any{"permission": fl.Arg(1), "generation": *generation, "confirm": *confirm})
	case "grant":
		if len(argv) != 2 {
			return errors.New(pluginUsage)
		}
		body := map[string]any{"instance": argv[0], "permission": argv[1], "generation": *generation, "permanent": *permanent}
		kind, id, hasID := strings.Cut(*scope, "=")
		if *scope != "network" && (!hasID || id == "" || len(id) > 1024 || strings.TrimSpace(id) != id || strings.Contains(id, "=") ||
			(kind != "node" && kind != "project" && kind != "session")) {
			return errors.New("invalid --scope")
		}
		var badDuration bool
		fl.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "for":
				badDuration = badDuration || *life < time.Second || *life%time.Millisecond != 0
			case "max-age":
				badDuration = badDuration || *maxAge < time.Millisecond || *maxAge%time.Millisecond != 0
			}
		})
		if badDuration {
			return errors.New("use whole milliseconds and at least one second for --for")
		}
		body["scopeKind"], body["scopeId"] = kind, id
		if *life != 0 {
			body["forMs"] = life.Milliseconds()
		}
		if *maxAge != 0 {
			body["maxAgeMs"] = maxAge.Milliseconds()
		}
		if *after != "" {
			m, err := parseAfter(*after)
			if err != nil {
				return err
			}
			body["after"] = m
		}
		return grantPlugin(call, *op, body, *confirm, in, out)
	}
	return errors.New(pluginUsage)
}

// grantPlugin grants, showing the risk of an elevated or critical
// permission and taking the person's typed confirmation: the plugin's id,
// and "<id> permanent" for a permanent critical grant. The confirmation
// goes under op with confirmSuffix.
func grantPlugin(call localCall, op string, body map[string]any, typed string, in *bufio.Reader, out io.Writer) error {
	id := body["instance"].(string)
	permanent := body["permanent"].(bool)
	answer, err := callJSON(call, "plugin.grant", op, body)
	if err != nil {
		return err
	}
	var g struct {
		Proposal, Tier, Risk string
		ExpiresMs            string `json:"expiresMs"`
	}
	if err := json.Unmarshal(answer, &g); err != nil {
		return err
	}
	if g.Tier == "standard" {
		_, err := fmt.Fprintf(out, "granted %s to %s\n", body["permission"], id)
		return err
	}
	want := id
	if permanent {
		want = id + " permanent"
	}
	_, _ = fmt.Fprintf(out, "%s is %s: it lets %s %s.\n", body["permission"], g.Tier, id, g.Risk)
	if g.Tier == "critical" {
		life := "for a day"
		if permanent {
			life = "with no expiry"
		} else if ms, _ := body["forMs"].(int64); ms != 0 {
			life = "for " + time.Duration(ms*int64(time.Millisecond)).String()
		}
		_, _ = fmt.Fprintf(out, "The grant lasts %s, and every use is audited.\n", life)
	}
	_, _ = fmt.Fprintf(out, "Scope %s %s.\n", body["scopeKind"], body["scopeId"])
	if typed == "" {
		_, _ = fmt.Fprintf(out, "Type %q to grant it: ", want)
		line, err := in.ReadSlice('\n')
		if len(line) > 256 || err != nil && (err != io.EOF || len(line) == 0) {
			return errors.New("not confirmed")
		}
		typed = strings.TrimSpace(string(line))
	}
	if typed != want {
		return errors.New("not confirmed: what was typed is not " + strconv.Quote(want))
	}
	body["typed"] = id
	if g.Tier == "critical" {
		if g.Proposal == "" {
			return errors.New("missing grant proposal")
		}
		body["proposal"] = g.Proposal
	}
	answer, err = callJSON(call, "plugin.grant", op+confirmSuffix, body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(answer, &g); err != nil {
		return err
	}
	until := ""
	if ms, err := strconv.ParseInt(g.ExpiresMs, 10, 64); err == nil && ms > 0 {
		until = " until " + time.UnixMilli(ms).Format(time.RFC3339)
	}
	_, err = fmt.Fprintf(out, "granted %s to %s%s\n", body["permission"], id, until)
	return err
}

func parseAfter(s string) (map[string]string, error) {
	m := map[string]string{}
	for part := range strings.SplitSeq(s, ",") {
		node, n, ok := strings.Cut(part, "=")
		if _, err := strconv.ParseUint(n, 10, 64); !ok || node == "" || err != nil {
			return nil, errors.New("--after takes NODE=N pairs, separated by commas")
		}
		m[node] = n
	}
	return m, nil
}

func callJSON(call localCall, name, op string, body map[string]any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return call(name, op, b)
}

func printAnswer(out io.Writer, answer []byte) error {
	if len(answer) == 0 {
		return nil
	}
	s, err := apiclient.Printable(answer)
	if err != nil {
		return err
	}
	if s == "{}" {
		return nil
	}
	_, err = fmt.Fprintln(out, s)
	return err
}

func printPlugins(out io.Writer, answer []byte) error {
	var list struct {
		Plugins []struct {
			ID, Kind, Version, Driver     string
			Enabled, DisabledHere, Hosted bool
		}
	}
	if err := json.Unmarshal(answer, &list); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tKIND\tVERSION\tSTATE\tHOSTED")
	for _, p := range list.Plugins {
		state := "enabled"
		switch {
		case p.DisabledHere:
			state = "disabled here"
		case !p.Enabled:
			state = "disabled"
		}
		hosted := "no"
		if p.Hosted {
			hosted = "yes"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.ID, p.Kind, p.Version, state, hosted)
	}
	return w.Flush()
}
