package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

func runSessionNew(ctx context.Context, args []string, makeClient func(string) sessionClient, stdin io.Reader, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("session new", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "operation id for idempotent retry")
	agent := fl.String("agent", "", "agent id (for example claude, codex, pi, fake)")
	cwd := fl.String("cwd", "", "working directory (default: Node scratch directory)")
	title := fl.String("title", "", "session title")
	model := fl.String("model", "", "model id")
	effort := fl.String("effort", "", "reasoning effort id")
	provider := fl.String("provider", "", "provider id")
	permission := fl.String("permission", "", "permission level id")
	var files stringFlags
	fl.Var(&files, "file", "file to attach (repeatable)")
	timeout := fl.Duration("timeout", 0, "timeout for the create command")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) > 1 || *timeout < 0 {
		return usageError("usage: vandra session new [--dir DIR] [--op OP] [--agent ID] [--cwd DIR] [--file PATH ...] [--json] [<text> | -]")
	}
	if len(files) > maxAttachmentsPerMsg {
		return usageError(fmt.Sprintf("at most %d files may be attached", maxAttachmentsPerMsg))
	}
	var prompt string
	if len(pos) == 1 {
		prompt, err = readPromptText(ctx, pos[0], stdin)
		if err != nil {
			return err
		}
	}
	absCwd := ""
	if *cwd != "" {
		absCwd, err = filepath.Abs(*cwd)
		if err != nil {
			return err
		}
	}
	opID, err := prepareOp(*op, *asJSON, stderr)
	if err != nil {
		return err
	}
	cl := makeClient(*dir)
	callCtx, cancel := withOptionalTimeout(ctx, *timeout)
	defer cancel()

	var attachments []map[string]any
	for _, p := range files {
		blob, name, uerr := cl.upload(callCtx, p)
		if uerr != nil {
			return fmt.Errorf("upload %s: %w", sanitizeTerminal(p, false), uerr)
		}
		attachments = append(attachments, map[string]any{"blob": blob, "name": name})
	}
	sessReq := map[string]any{}
	if *agent != "" {
		sessReq["agent"] = *agent
	}
	if absCwd != "" {
		sessReq["cwd"] = absCwd
	}
	if *title != "" {
		sessReq["title"] = *title
	}
	if *model != "" {
		sessReq["model"] = *model
	}
	if *effort != "" {
		sessReq["effort"] = *effort
	}
	if *provider != "" {
		sessReq["provider"] = *provider
	}
	if *permission != "" {
		sessReq["permission"] = *permission
	}
	if prompt != "" {
		sessReq["prompt"] = prompt
	}
	method := "session.create"
	var reqBody []byte
	if len(attachments) > 0 {
		method = "session.createWithFiles"
		reqBody, _ = json.Marshal(map[string]any{"session": sessReq, "attachments": attachments})
	} else {
		reqBody, _ = json.Marshal(sessReq)
	}
	answer, err := cl.call(callCtx, method, opID, reqBody)
	if err != nil {
		return handleMutationError(opID, "'vandra session list'", err, *asJSON, stdout)
	}
	var created apppb.CreatedSession
	if err := protojson.Unmarshal(answer, &created); err != nil || created.GetId() == "" {
		return errors.New("invalid create answer from Node")
	}
	if *asJSON {
		return writeJSONLine(stdout, map[string]any{
			"status": "created",
			"id":     created.GetId(),
			"uri":    created.GetUri(),
			"op":     opID,
		})
	}
	_, err = fmt.Fprintf(stdout, "%s\n", sanitizeTerminal(created.GetId(), false))
	return err
}

func runSessionSend(ctx context.Context, args []string, makeClient func(string) sessionClient, stdin io.Reader, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("session send", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "operation id for idempotent retry")
	var files stringFlags
	fl.Var(&files, "file", "file to attach (repeatable)")
	steer := fl.Bool("steer", false, "steer a running turn instead of queueing behind it")
	timeout := fl.Duration("timeout", 0, "timeout for the send command")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) < 1 || len(pos) > 2 || *timeout < 0 {
		return usageError("usage: vandra session send [--dir DIR] [--op OP] [--file PATH ...] [--steer] [--json] <session> [<text> | -]")
	}
	if len(files) > maxAttachmentsPerMsg {
		return usageError(fmt.Sprintf("at most %d files may be attached", maxAttachmentsPerMsg))
	}
	sessionID := pos[0]
	var text string
	if len(pos) == 2 {
		text, err = readPromptText(ctx, pos[1], stdin)
		if err != nil {
			return err
		}
	}
	if text == "" && len(files) == 0 {
		return usageError("a message needs text (or - for stdin) or at least one --file")
	}
	opID, err := prepareOp(*op, *asJSON, stderr)
	if err != nil {
		return err
	}
	cl := makeClient(*dir)

	callCtx, cancel := withOptionalTimeout(ctx, *timeout)
	defer cancel()
	var attachments []map[string]any
	for _, p := range files {
		blob, name, uerr := cl.upload(callCtx, p)
		if uerr != nil {
			return fmt.Errorf("upload %s: %w", sanitizeTerminal(p, false), uerr)
		}
		attachments = append(attachments, map[string]any{"blob": blob, "name": name})
	}
	req := map[string]any{
		"session": sessionID,
		"text":    text,
	}
	if len(attachments) > 0 {
		req["attachments"] = attachments
	}
	if *steer {
		req["steer"] = true
	}
	reqBody, _ := json.Marshal(req)
	if _, err := cl.call(callCtx, "session.send", opID, reqBody); err != nil {
		return handleMutationError(opID, "'vandra session read'", err, *asJSON, stdout)
	}
	if *asJSON {
		return writeJSONLine(stdout, map[string]any{
			"status":  "sent",
			"session": sessionID,
			"op":      opID,
		})
	}
	_, err = fmt.Fprintf(stdout, "sent to %s\n", sanitizeTerminal(sessionID, false))
	return err
}
