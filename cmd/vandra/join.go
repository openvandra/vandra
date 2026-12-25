package main

import (
	"context"
	"errors"
	"flag"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node"
)

func runJoin(args []string) error {
	fl := flag.NewFlagSet("join", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory for the Node's identity and state")
	name := fl.String("name", "", "name of this Node (default: hostname)")
	force := fl.Bool("force", false, "discard this directory's existing roster")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 1 {
		return errors.New("usage: vandra join [--dir DIR] [--name NAME] [--force] ['<invite link or HTTPS Node address>']")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	link := fl.Arg(0)
	if link == "" {
		// With no link, it joins a Node found on the local network.
		found, err := node.Discover(ctx, discoverWait)
		if err != nil {
			return apiclient.LocalNetworkError(err, true)
		}
		if link, err = chooseFound(found, os.Stdin, os.Stdout); err != nil {
			return err
		}
	}
	err := node.Join(ctx, node.JoinConfig{Dir: *dir, Name: *name, Force: *force, Out: os.Stdout}, link)
	return joinError(link, err)
}

func joinError(link string, err error) error {
	if err == nil {
		return nil
	}
	local := onLocalNetwork(link)
	err = apiclient.LocalNetworkError(err, local)
	if errors.Is(err, syscall.EHOSTUNREACH) && local {
		return &exitError{status: exitLocalNetwork, err: err}
	}
	return err
}

// exitLocalNetwork is join's exit status when a Node on the local network
// could not be reached at all. On macOS that is what a process sees when it
// was not allowed onto the local network, so the app reads it to say so.
const exitLocalNetwork = 3

// onLocalNetwork says whether the Node an invite link names is at an
// address on the local network.
func onLocalNetwork(link string) bool {
	inv, page, err := app.ParseInviteLink(link)
	if err != nil {
		return false
	}
	if inv.At != "" {
		page = inv.At
	}
	u, err := url.Parse(page)
	if err != nil {
		return false
	}
	return apiclient.LocalNetworkHost(u.Hostname())
}
