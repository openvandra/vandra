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

	"github.com/Bowl42/vandra/internal/apiclient"
	"github.com/Bowl42/vandra/internal/node"
)

const pluginUsage = `usage:
  vandra plugin list [--dir DIR] [--json]
  vandra plugin info|stats [--dir DIR] <id>
  vandra plugin enable|restart|retry [--dir DIR] <id>
  vandra plugin disable [--dir DIR] [--confirm "stops <kind>"] <id>
  vandra plugin grant [--dir DIR] [--scope network|node=ID|project=ID|session=ID]
                      [--for D] [--permanent] [--max-age D] [--after NODE=N,...]
                      [--confirm TEXT] <id> <permission>
  vandra plugin revoke [--dir DIR] [--generation HEX] <id> <permission>`

// localCall is one call of the Node's API through its control socket.
type localCall func(name string, body []byte) ([]byte, error)

// runPlugin is vandra plugin: the Network's plugins, managed from this
// machine's Node as the person at the machine.
func runPlugin(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(pluginUsage)
	}
	sub, args := args[0], args[1:]
	fl := flag.NewFlagSet("plugin "+sub, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	call := func(name string, body []byte) ([]byte, error) { return node.Call(*dir, name, body) }
	return pluginSubcommand(sub, fl, args, call, bufio.NewReader(stdin), stdout)
}

func pluginSubcommand(sub string, fl *flag.FlagSet, args []string, call localCall, in *bufio.Reader, out io.Writer) error {
	asJSON := fl.Bool("json", false, "print the answer as JSON")
	confirm := fl.String("confirm", "", `what to type, instead of being asked: the plugin's id, "<id> permanent", or "stops <kind>"`)
	scope := fl.String("scope", "network", "network, node=ID, project=ID or session=ID")
	life := fl.Duration("for", 0, "how long an elevated or critical grant lasts (critical: at most a day, the default)")
	permanent := fl.Bool("permanent", false, "a critical grant with no expiry; type \"<id> permanent\" to confirm it")
	maxAge := fl.Duration("max-age", 0, "how stale the Network's policy may be when a stale grant is used")
	after := fl.String("after", "", "the revokes the grant supersedes, as NODE=N,...")
	generation := fl.String("generation", "", "the instance generation, in hex; the active one if empty")
	if err := fl.Parse(args); err != nil {
		return err
	}
	argv := fl.Args()
	one := func(name string, body map[string]any) error {
		if len(argv) != 1 {
			return errors.New(pluginUsage)
		}
		body["instance"] = argv[0]
		answer, err := callJSON(call, name, body)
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
		answer, err := callJSON(call, "plugin.list", map[string]any{})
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
		kind, id, _ := strings.Cut(*scope, "=")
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
		return grantPlugin(call, body, *confirm, in, out)
	}
	return errors.New(pluginUsage)
}

// grantPlugin grants, showing the risk of an elevated or critical
// permission and taking the person's typed confirmation: the plugin's id,
// and "<id> permanent" for a permanent critical grant.
func grantPlugin(call localCall, body map[string]any, typed string, in *bufio.Reader, out io.Writer) error {
	id := body["instance"].(string)
	permanent := body["permanent"].(bool)
	answer, err := callJSON(call, "plugin.grant", body)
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
	if typed == "" {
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
		_, _ = fmt.Fprintf(out, "Type %q to grant it: ", want)
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return errors.New("not confirmed")
		}
		typed = strings.TrimSpace(line)
	}
	if typed != want {
		return errors.New("not confirmed: what was typed is not " + strconv.Quote(want))
	}
	body["typed"] = id
	if g.Tier == "critical" {
		body = map[string]any{"instance": id, "permission": body["permission"], "proposal": g.Proposal, "typed": id, "permanent": permanent}
	}
	answer, err = callJSON(call, "plugin.grant", body)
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

func callJSON(call localCall, name string, body map[string]any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return call(name, b)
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
