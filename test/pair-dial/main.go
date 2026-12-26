// Command pair-dial is a headless device for end-to-end tests.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

const usage = "usage: pair-dial [-state FILE] <invite link> | -state FILE dial <owner> | -state FILE reach <owner> | -state FILE key | -state FILE voice <owner> <url>... | -state FILE dictate <owner> | -state FILE token <owner> <name> <level> <scope> <seconds> | -state FILE revoke <owner> <id> | -state FILE calls <owner> | -state FILE lanapi <owner> on|off"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fl := flag.NewFlagSet("pair-dial", flag.ContinueOnError)
	path := fl.String("state", "", "save or load the paired device's JSON state")
	if err := fl.Parse(args); err != nil {
		return err
	}
	args = fl.Args()
	if len(args) == 1 && args[0] != "key" {
		return pair(args[0], *path)
	}
	voice := len(args) >= 3 && args[0] == "voice" || len(args) == 2 && args[0] == "dictate"
	tokens := len(args) >= 2 && (args[0] == "token" || args[0] == "revoke" || args[0] == "calls" || args[0] == "lanapi")
	if *path == "" || !voice && !tokens && (len(args) != 1 || args[0] != "key") && (len(args) != 2 || (args[0] != "dial" && args[0] != "reach")) {
		return errors.New(usage)
	}
	d, err := loadDevice(*path)
	if err != nil {
		return err
	}
	if args[0] == "key" {
		fmt.Println(d.Keypair.Public.String())
		return nil
	}
	n, roster, err := d.open()
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var key keywire.Key
	if args[0] == "reach" {
		owner, findErr := findOwner(roster, args[1])
		if findErr != nil {
			return findErr
		}
		key = owner.NoiseKey
	} else {
		key, err = dialOwner(ctx, n, roster, args[1])
	}
	if err != nil {
		return err
	}
	cl, err := state.NewClient(state.ForPeer(n, key), state.ClientOptions{})
	if err != nil {
		return err
	}
	if _, err := cl.Info(ctx); err != nil {
		return err
	}
	switch args[0] {
	case "voice":
		if err := saveVoice(ctx, cl, args[2:]); err != nil {
			return err
		}
		fmt.Println("voice saved")
	case "dictate":
		text, err := dictate(ctx, cl)
		if err != nil {
			return err
		}
		fmt.Println("dictated:", text)
	case "token":
		return createToken(ctx, cl, args[2:])
	case "revoke":
		if len(args) != 3 {
			return errors.New(usage)
		}
		return revokeToken(ctx, cl, args[2])
	case "calls":
		return printCalls(ctx, cl)
	case "lanapi":
		if len(args) != 3 || (args[2] != "on" && args[2] != "off") {
			return errors.New(usage)
		}
		return setLANAPI(ctx, cl, args[2] == "on")
	case "reach":
		fmt.Println("welcome 1", n.Path(key).Kind)
	default:
		fmt.Println("welcome 1")
	}
	return nil
}
