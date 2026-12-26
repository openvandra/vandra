package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/openvandra/vandra/internal/node"
)

func runPool(args []string) error {
	action := args[0]
	args = args[1:]
	if action == "pools" {
		action = "list"
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			action, args = args[0], args[1:]
		}
	}
	fl := flag.NewFlagSet("providers "+action, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	pool := fl.String("pool", "", "local pool name")
	agent := fl.String("agent", "", "agent id")
	members := fl.String("members", "", "ordered provider ids or own, separated by commas")
	policy := fl.String("policy", "ordered", "ordered or remaining")
	session := fl.String("session", "", "local session id")
	model := fl.String("model", "", "advertised model id or unique name")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("use providers pools list|set|remove|bind|unbind or providers status --pool NAME")
	}
	payload, err := json.Marshal(map[string]any{"action": action, "pool": *pool, "agent": *agent, "policy": *policy, "session": *session, "model": *model, "members": strings.Split(*members, ",")})
	if err != nil {
		return err
	}
	out, err := node.Ask(*dir, "providers pools "+string(payload))
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
