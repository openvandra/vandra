package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
	"google.golang.org/protobuf/encoding/protojson"
)

type providerClient struct {
	ask    func(dir, request string) (string, error)
	call   func(dir, name string, request []byte) ([]byte, error)
	stream func(ctx context.Context, dir, name string, request []byte, input io.Reader, output io.Writer) error
}

var defaultProviderClient = providerClient{
	ask:    node.Ask,
	call:   node.Call,
	stream: node.Stream,
}

// runProviders lists the running Node's providers or manages them. Keys are
// read from standard input so that they never appear among a process's
// arguments.
func runProviders(args []string) error {
	return runProvidersIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr, defaultProviderClient)
}

func runProvidersIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, cli providerClient) error {
	if len(args) > 0 {
		switch args[0] {
		case "pools", "status":
			return runPool(args)
		case "login":
			return runProvidersLogin(ctx, args[1:], stdin, stdout, stderr, cli)
		case "rename":
			return runProvidersRename(args[1:], stderr, cli)
		case "remove":
			return runProvidersRemove(args[1:], stderr, cli)
		}
	}
	add := len(args) > 0 && args[0] == "add"
	if add {
		args = args[1:]
	}
	fl := flag.NewFlagSet("providers", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	catalog := fl.String("catalog", "", "the model catalog's id of the provider")
	site := fl.String("site", "", "the catalogued provider's site")
	region := fl.String("region", "", "the catalogued provider's region")
	base := fl.String("url", "", "base URL of a relay or local server")
	mode := fl.String("mode", "checked", "how the URL is read: checked, corrected, exact or root")
	dialects := fl.String("dialects", "", "comma-separated dialects it is used through, such as anthropic.messages")
	bases := map[string]string{}
	fl.Func("base", "`dialect=URL`: the base of a dialect the relay serves elsewhere (repeatable)", func(v string) error {
		d, url, ok := strings.Cut(v, "=")
		if !ok {
			return errors.New("--base takes dialect=URL")
		}
		bases[d] = url
		return nil
	})
	models := fl.String("models", "", "comma-separated models to offer with it")
	account := fl.Bool("account", false, "a Claude account, by a token from `claude setup-token`")
	agent := fl.String("agent", "", "agent id for a local agent account, such as agy-acp")
	noLogin := fl.Bool("no-login", false, "create a local agent account without signing in yet")
	noKey := fl.Bool("no-key", false, "a relay or local server that takes no key, none read")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if !add {
		if fl.NArg() != 0 {
			return errors.New("usage: vandra providers [add|login|rename|remove ...] [--dir DIR]")
		}
		list, err := listProvidersInfo(*dir, cli)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		for _, p := range list {
			if p.Kind == "agent_account" {
				var info []string
				if p.Agent != "" {
					info = append(info, plain(p.Agent))
				}
				if p.AccountLabel != "" {
					info = append(info, plain(p.AccountLabel))
				}
				if p.Email != "" {
					info = append(info, plain(p.Email))
				}
				state := cmp.Or(plain(p.AccountState), "signed_out")
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
					plain(p.ID), plain(p.Name), plain(p.Kind),
					strings.Join(info, " · "), state, plain(strings.Join(p.Models, ",")))
				continue
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
				plain(p.ID), plain(p.Name), plain(p.Kind),
				plain(p.Catalog+p.BaseURL), plain(strings.Join(p.Dialects, ",")), plain(strings.Join(p.Models, ",")))
		}
		return w.Flush()
	}
	if *agent != "" || *noLogin {
		if *agent == "" {
			return errors.New("--no-login requires --agent")
		}
		if *account || *catalog != "" || *site != "" || *region != "" || *base != "" || *dialects != "" || *models != "" || len(bases) > 0 || *noKey {
			return errors.New("--agent cannot be combined with endpoint or Claude account flags")
		}
		if fl.NArg() != 1 || strings.TrimSpace(fl.Arg(0)) == "" {
			return errors.New("usage: vandra providers add --agent <agent> [--no-login] [--dir DIR] <name>")
		}
		id := drawOp()
		body, err := protojson.Marshal(&apppb.SaveProvider{
			Id:    id,
			Name:  strings.TrimSpace(fl.Arg(0)),
			Kind:  apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
			Local: true,
			Agent: strings.TrimSpace(*agent),
		})
		if err != nil {
			return err
		}
		if _, err := cli.call(*dir, "provider.save", body); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, id)
		if *noLogin {
			return nil
		}
		return runProviderSignIn(ctx, *dir, id, stdin, stdout, stderr, cli)
	}
	if fl.NArg() != 1 {
		return errors.New("usage: vandra providers add [--catalog ID [--site S] [--region R] | --url URL [--mode M] [--base D=URL ...] [--no-key]] --dialects D,... [--models M,...] [--account] [--agent ID [--no-login]] [--dir DIR] <name>")
	}
	var line string
	if !*noKey {
		var err error
		line, err = bufio.NewReader(io.LimitReader(stdin, 16<<10)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
	p := app.NewProvider{Name: fl.Arg(0), Account: *account, Catalog: *catalog, Site: *site, Region: *region, BaseURL: *base, Mode: *mode, Bases: bases, Secret: strings.TrimSpace(line), NoKey: *noKey}
	if *dialects != "" {
		p.Dialects = strings.Split(*dialects, ",")
	}
	if *models != "" {
		p.Models = strings.Split(*models, ",")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	answer, err := cli.ask(*dir, "providers add "+string(b))
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, answer)
	return nil
}

func runProvidersLogin(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, cli providerClient) error {
	fl := flag.NewFlagSet("providers login", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 1 {
		return errors.New("usage: vandra providers login [--dir DIR] <id|name>")
	}
	p, err := resolveLocalAgentAccount(*dir, fl.Arg(0), cli)
	if err != nil {
		return err
	}
	return runProviderSignIn(ctx, *dir, p.ID, stdin, stdout, stderr, cli)
}

func runProvidersRename(args []string, stderr io.Writer, cli providerClient) error {
	fl := flag.NewFlagSet("providers rename", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 2 || strings.TrimSpace(fl.Arg(1)) == "" {
		return errors.New("usage: vandra providers rename [--dir DIR] <id|name> <new-name>")
	}
	p, err := resolveLocalAgentAccount(*dir, fl.Arg(0), cli)
	if err != nil {
		return err
	}
	body, err := protojson.Marshal(&apppb.SaveProvider{
		Id:    p.ID,
		Name:  strings.TrimSpace(fl.Arg(1)),
		Kind:  apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
		Local: true,
		Agent: p.Agent,
	})
	if err != nil {
		return err
	}
	_, err = cli.call(*dir, "provider.save", body)
	return err
}

func runProvidersRemove(args []string, stderr io.Writer, cli providerClient) error {
	fl := flag.NewFlagSet("providers remove", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 1 {
		return errors.New("usage: vandra providers remove [--dir DIR] <id|name>")
	}
	p, err := resolveLocalAgentAccount(*dir, fl.Arg(0), cli)
	if err != nil {
		return err
	}
	body, err := protojson.Marshal(&apppb.DeleteProvider{
		Id: p.ID,
		Expected: &apppb.ProviderRevision{
			UpdatedMs:  p.UpdatedMs,
			KeyVersion: p.KeyVersion,
		},
	})
	if err != nil {
		return err
	}
	_, err = cli.call(*dir, "provider.delete", body)
	return err
}

func listProvidersInfo(dir string, cli providerClient) ([]app.ProviderInfo, error) {
	answer, err := cli.ask(dir, "providers")
	if err != nil {
		return nil, err
	}
	var list []app.ProviderInfo
	if err := json.Unmarshal([]byte(answer), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func resolveLocalAgentAccount(dir, target string, cli providerClient) (app.ProviderInfo, error) {
	list, err := listProvidersInfo(dir, cli)
	if err != nil {
		return app.ProviderInfo{}, err
	}
	for _, p := range list {
		if p.ID == target {
			if p.Kind != "agent_account" {
				return app.ProviderInfo{}, fmt.Errorf("provider %s is not a local agent account", plain(target))
			}
			return p, nil
		}
	}
	var match *app.ProviderInfo
	for i := range list {
		if list[i].Kind == "agent_account" && list[i].Name == target {
			if match != nil {
				return app.ProviderInfo{}, fmt.Errorf("more than one local agent account is named %q: use its id", plain(target))
			}
			match = &list[i]
		}
	}
	if match == nil {
		return app.ProviderInfo{}, fmt.Errorf("no local agent account %q", plain(target))
	}
	return *match, nil
}

func runProviderSignIn(ctx context.Context, dir, providerID string, stdin io.Reader, stdout, stderr io.Writer, cli providerClient) error {
	req, err := protojson.Marshal(&apppb.ProviderSignIn{Provider: providerID})
	if err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer func() {
		_ = inW.Close()
		_ = outR.Close()
	}()
	var streamErr error
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		streamErr = cli.stream(streamCtx, dir, "provider.signIn", req, inR, outW)
		_ = outW.Close()
	}()
	stopStream := func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		<-streamDone
	}

	stdinReader := bufio.NewReader(io.LimitReader(stdin, 16<<10))
	events := bufio.NewScanner(outR)
	events.Buffer(nil, 256<<10)
	var (
		doneSeen bool
		doneErr  error
	)
	for events.Scan() {
		var ev apppb.ProviderSignInEvent
		if err := protojson.Unmarshal(events.Bytes(), &ev); err != nil {
			stopStream()
			return errors.New("invalid sign-in event from Node")
		}
		switch kind := ev.Event.(type) {
		case *apppb.ProviderSignInEvent_Challenge:
			c := kind.Challenge
			if url := plain(c.GetUrl()); url != "" {
				_, _ = fmt.Fprintf(stdout, "Open this link in your browser:\n  %s\n", url)
			}
			if code := plain(c.GetCode()); code != "" {
				_, _ = fmt.Fprintf(stdout, "Code: %s\n", code)
			}
			_, _ = fmt.Fprint(stderr, "Paste the authorization code or callback URL: ")
			type lineResult struct {
				line string
				err  error
			}
			lineCh := make(chan lineResult, 1)
			go func() {
				line, err := stdinReader.ReadString('\n')
				lineCh <- lineResult{line: line, err: err}
			}()
			var line string
			var readErr error
			select {
			case res := <-lineCh:
				line, readErr = res.line, res.err
			case <-ctx.Done():
				stopStream()
				return ctx.Err()
			case <-streamDone:
				stopStream()
				if streamErr != nil {
					return streamErr
				}
				return errors.New("sign-in stream ended before completion")
			}
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				stopStream()
				return readErr
			}
			code := strings.TrimSpace(line)
			if code == "" {
				stopStream()
				return errors.New("sign-in cancelled: no authorization code provided")
			}
			reply, err := protojson.Marshal(&apppb.ProviderSignInReply{Code: code})
			if err != nil {
				stopStream()
				return err
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, reply); err != nil {
				stopStream()
				return err
			}
			compact.WriteByte('\n')
			if _, err := inW.Write(compact.Bytes()); err != nil {
				stopStream()
				return err
			}
			_ = inW.Close()
		case *apppb.ProviderSignInEvent_Done:
			doneSeen = true
			if kind.Done.GetSignedIn() {
				_, _ = fmt.Fprintln(stdout, "Signed in.")
			} else {
				doneErr = errors.New(plain(cmp.Or(kind.Done.GetProblem(), "sign-in failed")))
			}
		}
	}
	_ = inW.Close()
	_ = outR.Close()
	<-streamDone
	if doneErr != nil {
		return doneErr
	}
	if err := events.Err(); err != nil {
		return err
	}
	if streamErr != nil {
		return streamErr
	}
	if !doneSeen {
		return errors.New("sign-in ended before completing")
	}
	return nil
}
