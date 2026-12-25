package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/openvandra/vandra/internal/apiclient"
)

// defaultAPI is where a Node on this machine serves, as vandra node
// listens by default.
const defaultAPI = "http://127.0.0.1:7878"

// apiFlags are the flags vandra api and vandra mcp share: which Node, and
// the token, which is better given in VANDRA_TOKEN than on a command line
// others may read.
func apiFlags(fl *flag.FlagSet) (node, token *string) {
	node = fl.String("node", envOr("VANDRA_NODE", defaultAPI), "the Node's address: https://…, or http:// on this machine (VANDRA_NODE)")
	token = fl.String("token", "", "a personal access token; default VANDRA_TOKEN")
	return node, token
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func apiClient(node, token string) (*apiclient.Client, error) {
	if token == "" {
		token = os.Getenv("VANDRA_TOKEN")
	}
	if token == "" {
		return nil, errors.New("no token: set VANDRA_TOKEN to one made in Settings, Access tokens")
	}
	return apiclient.New(node, token)
}

// runAPI is vandra api: one call of the HTTP API, its answer printed.
//
//	vandra api <method> ['<json>' | -]
//	vandra api events|session.list [--cursor C] [--limit N]
func runAPI(args []string, stdin io.Reader, stdout io.Writer) error {
	fl := flag.NewFlagSet("api", flag.ContinueOnError)
	node, token := apiFlags(fl)
	cursor := fl.String("cursor", "", "for events or session.list: read after this cursor")
	limit := fl.Int("limit", 0, "for events or session.list: at most this many")
	// Flags may follow the method too, as the usage writes events' own.
	var pos []string
	for {
		if err := fl.Parse(args); err != nil {
			return err
		}
		if fl.NArg() == 0 {
			break
		}
		pos = append(pos, fl.Arg(0))
		args = fl.Args()[1:]
	}
	if len(pos) < 1 || len(pos) > 2 {
		return errors.New("usage: vandra api [--node URL] <method> ['<json>' | -], or vandra api events|session.list [--cursor C] [--limit N]")
	}
	var request json.RawMessage
	if pos[0] == "session.list" && (*cursor != "" || *limit != 0) {
		if len(pos) > 1 || *limit < 0 {
			return errors.New("session.list takes a JSON body or --cursor and a non-negative --limit")
		}
		request, _ = json.Marshal(map[string]any{"cursor": *cursor, "limit": *limit})
	}
	if len(pos) == 2 {
		if pos[0] == "events" {
			return errors.New("api events takes no request body")
		}
		if pos[1] == "-" {
			body, err := readAPIRequest(stdin)
			if err != nil {
				return err
			}
			request = body
		} else {
			request = json.RawMessage(pos[1])
		}
	}
	cl, err := apiClient(*node, *token)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var answer json.RawMessage
	switch method := pos[0]; method {
	case "events":
		answer, err = cl.Events(ctx, *cursor, *limit)
	default:
		answer, err = cl.Call(ctx, method, request)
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

// runMCP is vandra mcp: a Model Context Protocol server on standard input
// and output, for an agent outside Vandra; its tools are what the token
// may call.
func runMCP(args []string, stdin io.Reader, stdout io.Writer) error {
	fl := flag.NewFlagSet("mcp", flag.ContinueOnError)
	node, token := apiFlags(fl)
	if err := fl.Parse(args); err != nil {
		return err
	}
	cl, err := apiClient(*node, *token)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return cl.ServeMCP(ctx, stdin, stdout)
}

func readAPIRequest(stdin io.Reader) ([]byte, error) {
	// Match the Node's HTTP request limit. One more byte distinguishes
	// an oversized request from a complete one at the limit.
	const limitBytes = 1 << 20
	body, err := io.ReadAll(io.LimitReader(stdin, limitBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > limitBytes {
		return nil, errors.New("API request exceeds 1 MiB")
	}
	if !json.Valid(body) || bytes.TrimSpace(body)[0] != '{' {
		return nil, errors.New("expected a JSON object on standard input")
	}
	return body, nil
}
