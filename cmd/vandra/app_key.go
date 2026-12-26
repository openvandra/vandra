package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/openvandra/vandra/internal/node"
)

func runAppKey(args []string) error {
	return printAppKey(os.Stdout, args)
}

func printAppKey(out io.Writer, args []string) error {
	fl := flag.NewFlagSet("app-key", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("usage: vandra app-key [--dir DIR]")
	}
	answer, err := node.Ask(*dir, "app key")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, answer)
	return err
}
