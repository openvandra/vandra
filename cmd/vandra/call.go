package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/node"
)

// runCall is vandra call: one call of the API of the Node running on this
// machine, through its control socket, as the device of the person at the
// machine; its answer printed as JSON. A collection's name reads its rows.
// With --op, a command sent again under the same op runs once.
//
//	vandra call [--dir DIR] [--op OP] <method or collection> ['<json>' | -]
func runCall(args []string, stdin io.Reader, stdout io.Writer) error {
	fl := flag.NewFlagSet("call", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "the command's id, the same when it is sent again")
	stream := fl.Bool("stream", false, "open a channel with one JSON frame per line on stdin and stdout")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() < 1 || fl.NArg() > 2 {
		return errors.New("usage: vandra call [--dir DIR] [--op OP | --stream] <method or collection> ['<json>' | -]")
	}
	if *stream {
		if *op != "" || fl.Arg(1) == "-" {
			return errors.New("a stream takes its opening request as an argument and frames on stdin")
		}
		return node.Stream(context.Background(), *dir, fl.Arg(0), []byte(fl.Arg(1)), stdin, stdout)
	}
	var request []byte
	if fl.NArg() == 2 {
		request = []byte(fl.Arg(1))
		if fl.Arg(1) == "-" {
			b, err := readAPIRequest(stdin)
			if err != nil {
				return err
			}
			request = b
		}
	}
	answer, err := node.CallOp(*dir, fl.Arg(0), *op, request)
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
