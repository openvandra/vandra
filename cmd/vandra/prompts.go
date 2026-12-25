package main

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
	"google.golang.org/protobuf/encoding/protojson"
)

const promptsUsage = "usage: vandra prompts [--dir DIR] or vandra prompts answer [--dir DIR] [--op OP] <id> open|dismiss"

// runPrompts is vandra prompts: the prompts of this machine's Node alone,
// not the Network's other Nodes, listed once, or one answered. An answer
// goes under an op, drawn and printed before it is sent when not given,
// so that one whose answer was lost is sent again with the same op and
// runs once; open prints the link, which it never opens itself.
func runPrompts(args []string, stdout, stderr io.Writer) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fl := flag.NewFlagSet("prompts "+sub, flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "the answer's id, the same when it is sent again")
	if err := fl.Parse(args); err != nil {
		return err
	}
	switch {
	case sub == "list" && fl.NArg() == 0 && *op == "":
		answer, err := node.Call(*dir, "prompt.list", nil)
		if err != nil {
			return err
		}
		var l apppb.ListedPrompts
		if err := protojson.Unmarshal(answer, &l); err != nil {
			return errors.New("the Node's answer is not a list of prompts")
		}
		writePrompts(stdout, l.GetPrompts(), time.Now())
		if l.GetPartial() {
			_, _ = fmt.Fprintln(stderr, "some prompts are not listed: there are more than one answer holds")
		}
		return nil
	case sub == "answer" && fl.NArg() == 2:
		if *op == "" {
			*op = drawOp()
			_, _ = fmt.Fprintln(stderr, "op "+*op)
		}
		body, _ := json.Marshal(map[string]string{"prompt": fl.Arg(0), "action": fl.Arg(1)})
		answer, err := node.CallOp(*dir, "prompt.answer", *op, body)
		if err != nil {
			return err
		}
		var a apppb.PromptAnswered
		if err := protojson.Unmarshal(answer, &a); err != nil {
			return errors.New("the Node's answer is not a prompt's answer")
		}
		if a.GetUrl() != "" {
			_, err = fmt.Fprintln(stdout, plain(a.GetUrl()))
			return err
		}
		_, err = fmt.Fprintln(stdout, "answered "+plain(fl.Arg(1)))
		return err
	}
	return errors.New(promptsUsage)
}

// writePrompts writes each prompt as a line of what it is and its state,
// with what its link says beneath.
func writePrompts(w io.Writer, prompts []*apppb.ListedPrompt, now time.Time) {
	if len(prompts) == 0 {
		_, _ = fmt.Fprintln(w, "no prompts")
		return
	}
	for _, lp := range prompts {
		p := lp.GetPrompt()
		state := "pending, " + time.UnixMilli(p.GetExpiresMs()).Sub(now).Round(time.Second).String() + " left"
		if c := p.GetClosed(); c != nil {
			state = strings.ToLower(strings.TrimPrefix(c.GetOutcome().String(), "PROMPT_OUTCOME_"))
			if c.GetAction() != "" {
				state += " " + c.GetAction()
			}
		}
		_, _ = fmt.Fprintf(w, "%s  %s  %s\n", p.GetId(), plain(lp.GetSession()), state)
		if l := p.GetLink(); l != nil {
			_, _ = fmt.Fprintf(w, "  %s  [%s]\n", plain(l.GetTitle()), plain(l.GetHost()))
			if l.GetReason() != "" {
				_, _ = fmt.Fprintf(w, "  %s\n", plain(l.GetReason()))
			}
		}
	}
}

// plain is s without what a terminal would act on: control and format
// characters, line breaks as spaces.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
}

func drawOp() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}
