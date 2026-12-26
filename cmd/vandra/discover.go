package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

// discoverWait is how long a search listens for answers.
const discoverWait = 2 * time.Second

func runDiscover(args []string) error {
	fl := flag.NewFlagSet("discover", flag.ContinueOnError)
	asJSON := fl.Bool("json", false, "print a JSON array")
	wait := fl.Duration("wait", discoverWait, "how long to listen for answers")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 || *wait <= 0 || *wait > time.Minute {
		return errors.New("usage: vandra discover [--json] [--wait DURATION up to 1m]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	found, err := node.Discover(ctx, *wait)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(found)
	}
	for _, f := range found {
		fmt.Printf("%s\t%.12s\t%s\n", f.Name, f.Key, f.Link)
	}
	return nil
}

// chooseFound lists the Nodes found and reads which one to join.
func chooseFound(found []node.Found, in io.Reader, out io.Writer) (string, error) {
	if len(found) == 0 {
		return "", errors.New("no Node found on the local network; join with an invite link instead")
	}
	for i, f := range found {
		_, _ = fmt.Fprintf(out, "%d. %s (%.12s)\n", i+1, f.Name, f.Key)
	}
	_, _ = fmt.Fprint(out, "Join which? ")
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(found) {
		return "", fmt.Errorf("choose a number from 1 to %d", len(found))
	}
	return found[n-1].Link, nil
}
