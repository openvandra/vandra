package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node"
)

// Token management always uses the owner's control socket, even when
// VANDRA_NODE and VANDRA_TOKEN are set.
func runTokens(args []string, stdout io.Writer) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fl := flag.NewFlagSet("tokens "+sub, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if sub == "create" {
		return createCLIToken(fl, dir, args, stdout)
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	var answer []byte
	var err error
	switch {
	case sub == "list" && fl.NArg() == 0:
		answer, err = node.Call(*dir, "tokens", nil)
	case sub == "revoke" && fl.NArg() == 1:
		body, _ := json.Marshal(map[string]string{"id": fl.Arg(0)})
		answer, err = node.Call(*dir, "token.revoke", body)
	default:
		return errors.New("usage: vandra tokens list [--dir DIR] or vandra tokens revoke [--dir DIR] <id>")
	}
	if err != nil {
		return err
	}
	out, err := apiclient.Printable(answer)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, out)
	return err
}

func createCLIToken(fl *flag.FlagSet, dir *string, args []string, stdout io.Writer) error {
	name := fl.String("name", "", "what the token is for")
	level := fl.String("level", "read", "read, message or control")
	scope := fl.String("scope", "node", "network, node, project=<directory> or session=<id>")
	expires := fl.Duration("expires", 30*24*time.Hour, "how long it lasts, at most a year")
	input := fl.Bool("request-input", false, "a read token may read the raw input of permission requests at their Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 || strings.TrimSpace(*name) == "" {
		return errors.New("usage: vandra tokens create [--dir DIR] --name N [--level L] [--scope S] [--expires D] [--request-input]")
	}
	switch *level {
	case "read", "message", "control":
	default:
		return errors.New("level must be read, message or control")
	}
	if *input && *level != "read" {
		return errors.New("--request-input is for a read token alone")
	}
	sc, err := tokenScope(*scope)
	if err != nil {
		return err
	}
	token, id, hash, err := app.NewToken()
	if err != nil {
		return err
	}
	// Only the hash goes to the Node. Print the secret once, after acceptance.
	req, err := json.Marshal(map[string]any{
		"id": id, "hash": hash[:], "name": *name, "scope": sc,
		"level":        "TOKEN_LEVEL_" + strings.ToUpper(*level),
		"expiresMs":    fmt.Sprint(time.Now().Add(*expires).UnixMilli()),
		"requestInput": *input,
	})
	if err != nil {
		return err
	}
	if _, err := node.Call(*dir, "token.create", req); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, token)
	return err
}

func tokenScope(scope string) (map[string]any, error) {
	kind, value, _ := strings.Cut(scope, "=")
	switch {
	case scope == "network" || scope == "node":
		return map[string]any{scope: struct{}{}}, nil
	case kind == "project" && value != "":
		return map[string]any{kind: map[string]string{"dir": value}}, nil
	case kind == "session" && value != "":
		return map[string]any{kind: value}, nil
	}
	return nil, errors.New("scope must be network, node, project=<directory> or session=<id>")
}
