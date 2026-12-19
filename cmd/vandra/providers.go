package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/node"
)

// runProviders lists the running Node's providers or adds one. The key is
// read from standard input so that it never appears among a process's
// arguments.
func runProviders(args []string) error {
	if len(args) > 0 && (args[0] == "pools" || args[0] == "status") {
		return runPool(args)
	}
	add := len(args) > 0 && args[0] == "add"
	if add {
		args = args[1:]
	}
	fl := flag.NewFlagSet("providers", flag.ContinueOnError)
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
	noKey := fl.Bool("no-key", false, "a relay or local server that takes no key, none read")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if !add {
		if fl.NArg() != 0 {
			return errors.New("usage: vandra providers [add ...] [--dir DIR]")
		}
		answer, err := node.Ask(*dir, "providers")
		if err != nil {
			return err
		}
		var list []app.ProviderInfo
		if err := json.Unmarshal([]byte(answer), &list); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, p := range list {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Kind, p.Catalog+p.BaseURL, strings.Join(p.Dialects, ","), strings.Join(p.Models, ","))
		}
		return w.Flush()
	}
	if fl.NArg() != 1 {
		return errors.New("usage: vandra providers add [--catalog ID [--site S] [--region R] | --url URL [--mode M] [--base D=URL ...] [--no-key]] --dialects D,... [--models M,...] [--account] [--dir DIR] <name>")
	}
	var line string
	if !*noKey {
		var err error
		line, err = bufio.NewReader(io.LimitReader(os.Stdin, 16<<10)).ReadString('\n')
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
	answer, err := node.Ask(*dir, "providers add "+string(b))
	if err != nil {
		return err
	}
	fmt.Println(answer)
	return nil
}
