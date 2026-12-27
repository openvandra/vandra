package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"text/tabwriter"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

const sessionUsage = `usage:
  vandra session list [--dir DIR] [--limit N] [--cursor C] [--json]
  vandra session new [--dir DIR] [--op OP] [--agent ID] [--cwd DIR] [--title TEXT]
                     [--model ID] [--effort ID] [--provider ID] [--permission ID]
                     [--file PATH ...] [--follow] [--wait DURATION] [--timeout DURATION]
                     [--json] [<text> | -]
  vandra session send [--dir DIR] [--op OP] [--file PATH ...] [--steer] [--follow]
                      [--wait DURATION] [--timeout DURATION] [--json] <session> [<text> | -]
  vandra session read [--dir DIR] [--limit N] [--before CURSOR] [--json] <session>
  vandra session follow [--dir DIR] [--cursor CURSOR] [--wait DURATION] [--json] <session>
  vandra session cancel [--dir DIR] [--op OP] [--timeout DURATION] [--json] <session>
  vandra session archive [--dir DIR] [--op OP] [--cascade] [--timeout DURATION] [--json] <session>

Exit codes: 0 success, 1 failure, 2 usage error, 4 waiting for approval, 5 uncertain outcome.
Mutating commands draw an --op id if omitted; on timeout or disconnect the outcome is
uncertain and is never auto-resent. Retry with the same --op to check or complete once.`

func runSession(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		if len(args) > 0 {
			_, _ = fmt.Fprintln(stdout, sessionUsage)
			return nil
		}
		return usageError(sessionUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return sessionCommand(ctx, args, localSessionClient, stdin, stdout, stderr)
}

func sessionCommand(ctx context.Context, args []string, makeClient func(dir string) sessionClient, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError(sessionUsage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return runSessionList(ctx, rest, makeClient, stdout)
	case "new":
		return runSessionNew(ctx, rest, makeClient, stdin, stdout, stderr)
	case "send":
		return runSessionSend(ctx, rest, makeClient, stdin, stdout, stderr)
	case "read":
		return runSessionRead(ctx, rest, makeClient, stdout)
	case "follow":
		return runSessionFollow(ctx, rest, makeClient, stdout, stderr)
	case "cancel":
		return runSessionCancel(ctx, rest, makeClient, stdout, stderr)
	case "archive":
		return runSessionArchive(ctx, rest, makeClient, stdout, stderr)
	default:
		return usageError(sessionUsage)
	}
}

func runSessionList(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout io.Writer) error {
	fl := flag.NewFlagSet("session list", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	limit := fl.Int("limit", 0, "maximum sessions to list (0 for Node default)")
	cursor := fl.String("cursor", "", "pagination cursor from previous list")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 0 || *limit < 0 {
		return usageError("usage: vandra session list [--dir DIR] [--limit N] [--cursor C] [--json]")
	}
	req := map[string]any{}
	if *limit > 0 {
		req["limit"] = *limit
	}
	if *cursor != "" {
		req["cursor"] = *cursor
	}
	body, _ := json.Marshal(req)
	answer, err := makeClient(*dir).call(ctx, "session.list", "", body)
	if err != nil {
		return err
	}
	var listed apppb.ListedSessions
	if err := protojson.Unmarshal(answer, &listed); err != nil {
		return errors.New("invalid session list from Node")
	}
	if *asJSON {
		type sessionJSON struct {
			ID       string `json:"id"`
			URI      string `json:"uri,omitempty"`
			Title    string `json:"title"`
			Agent    string `json:"agent"`
			State    string `json:"state"`
			Model    string `json:"model,omitempty"`
			Provider string `json:"provider,omitempty"`
			Cwd      string `json:"cwd,omitempty"`
			ActiveMs int64  `json:"activeMs,omitempty"`
		}
		rows := make([]sessionJSON, 0, len(listed.GetSessions()))
		for _, s := range listed.GetSessions() {
			rows = append(rows, sessionJSON{
				ID:       s.GetId(),
				URI:      s.GetUri(),
				Title:    s.GetTitle(),
				Agent:    s.GetAgent(),
				State:    sessionStateLabel(s.GetState()),
				Model:    s.GetModel(),
				Provider: s.GetProvider(),
				Cwd:      s.GetCwd(),
				ActiveMs: s.GetActiveMs(),
			})
		}
		return writeJSONLine(stdout, map[string]any{
			"sessions":   rows,
			"nextCursor": listed.GetNextCursor(),
			"partial":    listed.GetPartial(),
			"truncated":  listed.GetTruncated(),
		})
	}
	if len(listed.GetSessions()) == 0 {
		_, err = fmt.Fprintln(stdout, "no sessions")
		return err
	}
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tSTATE\tAGENT\tTITLE\tCWD")
	for _, s := range listed.GetSessions() {
		title := sanitizeTerminal(s.GetTitle(), false)
		if title == "" {
			title = "(untitled)"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			sanitizeTerminal(s.GetId(), false),
			sessionStateLabel(s.GetState()),
			sanitizeTerminal(s.GetAgent(), false),
			title,
			sanitizeTerminal(s.GetCwd(), false),
		)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if listed.GetNextCursor() != "" {
		_, err = fmt.Fprintf(stdout, "more sessions available: --cursor %s\n", sanitizeTerminal(listed.GetNextCursor(), false))
		return err
	}
	return nil
}

func runSessionRead(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout io.Writer) error {
	fl := flag.NewFlagSet("session read", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	limit := fl.Int("limit", 0, "maximum transcript items (1 to 200; 0 uses Node default 40)")
	before := fl.String("before", "", "cursor from an earlier read to fetch older items")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 || *limit < 0 || *limit > 200 {
		return usageError("usage: vandra session read [--dir DIR] [--limit N] [--before CURSOR] [--json] <session>")
	}
	req := map[string]any{"session": pos[0]}
	if *limit > 0 {
		req["limit"] = *limit
	}
	if *before != "" {
		req["before"] = *before
	}
	body, _ := json.Marshal(req)
	answer, err := makeClient(*dir).call(ctx, "session.read", "", body)
	if err != nil {
		return err
	}
	var read apppb.SessionRead
	if err := protojson.Unmarshal(answer, &read); err != nil {
		return errors.New("invalid session read answer from Node")
	}
	if *asJSON {
		turns := make([]map[string]string, 0, len(read.GetTurns()))
		for _, t := range read.GetTurns() {
			turns = append(turns, map[string]string{"role": t.GetRole(), "text": t.GetText()})
		}
		return writeJSONLine(stdout, map[string]any{
			"session": pos[0],
			"title":   read.GetSession().GetTitle(),
			"agent":   read.GetSession().GetAgent(),
			"project": read.GetSession().GetProject(),
			"turns":   turns,
			"before":  read.GetBefore(),
		})
	}
	if len(read.GetTurns()) == 0 {
		_, err = fmt.Fprintln(stdout, "no messages")
		return err
	}
	for _, t := range read.GetTurns() {
		printTurn(stdout, t.GetRole(), t.GetText())
	}
	if read.GetBefore() != "" {
		_, err = fmt.Fprintf(stdout, "older messages available: --before %s\n", sanitizeTerminal(read.GetBefore(), false))
		return err
	}
	return nil
}

func runSessionCancel(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("session cancel", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "operation id for idempotent retry")
	timeout := fl.Duration("timeout", 0, "timeout for the cancel command")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 || *timeout < 0 {
		return usageError("usage: vandra session cancel [--dir DIR] [--op OP] [--timeout DURATION] [--json] <session>")
	}
	opID, err := prepareOp(*op, *asJSON, stderr)
	if err != nil {
		return err
	}
	callCtx, cancel := withOptionalTimeout(ctx, *timeout)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"session": pos[0]})
	if _, err := makeClient(*dir).call(callCtx, "turn.cancel", opID, body); err != nil {
		return handleMutationError(opID, err, *asJSON, stdout)
	}
	if *asJSON {
		return writeJSONLine(stdout, map[string]any{
			"status":  "cancelled",
			"session": pos[0],
			"op":      opID,
		})
	}
	_, err = fmt.Fprintf(stdout, "cancelled %s\n", sanitizeTerminal(pos[0], false))
	return err
}

func runSessionArchive(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("session archive", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "operation id for idempotent retry")
	cascade := fl.Bool("cascade", false, "also archive idle descendant sessions")
	timeout := fl.Duration("timeout", 0, "timeout for the archive command")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 || *timeout < 0 {
		return usageError("usage: vandra session archive [--dir DIR] [--op OP] [--cascade] [--timeout DURATION] [--json] <session>")
	}
	opID, err := prepareOp(*op, *asJSON, stderr)
	if err != nil {
		return err
	}
	callCtx, cancel := withOptionalTimeout(ctx, *timeout)
	defer cancel()
	req := map[string]any{"session": pos[0]}
	if *cascade {
		req["cascade"] = true
	}
	body, _ := json.Marshal(req)
	answer, err := makeClient(*dir).call(callCtx, "session.archive", opID, body)
	if err != nil {
		return handleMutationError(opID, err, *asJSON, stdout)
	}
	var res apppb.ArchiveResult
	if len(answer) > 0 {
		if err := protojson.Unmarshal(answer, &res); err != nil {
			return errors.New("invalid archive answer from Node")
		}
	}
	if *asJSON {
		cascaded := make([]map[string]string, 0, len(res.GetCascaded()))
		for _, c := range res.GetCascaded() {
			cascaded = append(cascaded, map[string]string{"id": c.GetId(), "title": c.GetTitle()})
		}
		kept := make([]map[string]string, 0, len(res.GetKept()))
		for _, k := range res.GetKept() {
			kept = append(kept, map[string]string{"id": k.GetId(), "title": k.GetTitle(), "reason": k.GetReason()})
		}
		return writeJSONLine(stdout, map[string]any{
			"status":   "archived",
			"session":  pos[0],
			"op":       opID,
			"cascaded": cascaded,
			"kept":     kept,
		})
	}
	_, _ = fmt.Fprintf(stdout, "archived %s\n", sanitizeTerminal(pos[0], false))
	for _, c := range res.GetCascaded() {
		_, _ = fmt.Fprintf(stdout, "  cascaded %s  %s\n", sanitizeTerminal(c.GetId(), false), sanitizeTerminal(c.GetTitle(), false))
	}
	for _, k := range res.GetKept() {
		_, _ = fmt.Fprintf(stdout, "  kept %s  %s (%s)\n", sanitizeTerminal(k.GetId(), false), sanitizeTerminal(k.GetTitle(), false), sanitizeTerminal(k.GetReason(), false))
	}
	return nil
}
