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
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

const requestsUsage = `usage:
  vandra requests [list] [--dir DIR] [--session ID] [--json]
  vandra requests show [--dir DIR] [--json] <request-id>
  vandra requests answer [--dir DIR] [--op OP] [--option ID] [--message TEXT]
                         [--answer QID=VALUE ...] [--text QID=TEXT ...] [--decline]
                         [--timeout DURATION] [--json] <request-id>

Each request is shown in full before answering and answered individually.
There is no batch approve-all option, and truncated tool inputs may only be rejected.
The Node deduplicates --op retries only under the same CLI device identity and within
its retention window; on uncertain outcome check with 'vandra requests' first.`

func runRequests(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		_, _ = fmt.Fprintln(stdout, requestsUsage)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return requestsCommand(ctx, args, localSessionClient, stdin, stdout, stderr)
}

func requestsCommand(ctx context.Context, args []string, makeClient func(string) sessionClient, stdin io.Reader, stdout, stderr io.Writer) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return runRequestsList(ctx, args, makeClient, stdout)
	case "show":
		return runRequestsShow(ctx, args, makeClient, stdout)
	case "answer":
		return runRequestsAnswer(ctx, args, makeClient, stdin, stdout, stderr)
	default:
		return usageError(requestsUsage)
	}
}

func runRequestsList(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout io.Writer) error {
	fl := flag.NewFlagSet("requests list", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	session := fl.String("session", "", "filter to one session id")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 0 {
		return usageError("usage: vandra requests [list] [--dir DIR] [--session ID] [--json]")
	}
	list, truncated, err := fetchPendingRequests(ctx, makeClient(*dir), *session)
	if err != nil {
		return err
	}
	if truncated {
		return errors.New("requests list truncated by Node limit; cannot guarantee all pending requests were read")
	}
	if *asJSON {
		out := make([]map[string]any, 0, len(list))
		for _, r := range list {
			out = append(out, requestToJSON(r))
		}
		return writeJSONLine(stdout, map[string]any{"requests": out})
	}
	if len(list) == 0 {
		_, err = fmt.Fprintln(stdout, "no pending requests")
		return err
	}
	for i, r := range list {
		if i > 0 {
			if _, err := fmt.Fprintln(stdout); err != nil {
				return err
			}
		}
		if err := writeRequestDetail(stdout, r); err != nil {
			return err
		}
	}
	return nil
}

func runRequestsShow(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout io.Writer) error {
	fl := flag.NewFlagSet("requests show", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 {
		return usageError("usage: vandra requests show [--dir DIR] [--json] <request-id>")
	}
	r, err := findPendingRequest(ctx, makeClient(*dir), pos[0])
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSONLine(stdout, requestToJSON(r))
	}
	return writeRequestDetail(stdout, r)
}

func runRequestsAnswer(ctx context.Context, args []string, makeClient func(string) sessionClient, stdin io.Reader, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("requests answer", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	op := fl.String("op", "", "operation id for idempotent retry")
	option := fl.String("option", "", "permission option id")
	message := fl.String("message", "", "optional message with a rejection or declined questions")
	var answersFlag stringFlags
	fl.Var(&answersFlag, "answer", "question answer as QID=VALUE (repeatable)")
	var textFlag stringFlags
	fl.Var(&textFlag, "text", "typed free-text answer as QID=TEXT (repeatable)")
	decline := fl.Bool("decline", false, "decline a questions or secret request")
	timeout := fl.Duration("timeout", 0, "timeout for the answer command")
	asJSON := fl.Bool("json", false, "print JSON output")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 || *timeout < 0 {
		return usageError("usage: vandra requests answer [--dir DIR] [--op OP] [--option ID] [--message TEXT] [--answer QID=VALUE ...] [--decline] [--json] <request-id>")
	}
	reqID := pos[0]
	cl := makeClient(*dir)
	r, err := findPendingRequest(ctx, cl, reqID)

	var payload map[string]any
	sessionID := ""
	kind := ""
	if err != nil {
		// If the request is no longer pending (and the list was not truncated),
		// an explicit --op with explicit flags can still retrieve the Node's
		// idempotent result from a timed-out first attempt.
		if errors.Is(err, errRequestNotFound) && *op != "" {
			if p, ok := buildReplayAnswer(reqID, *option, *message, answersFlag, textFlag, *decline); ok {
				payload = p
			}
		}
		if payload == nil {
			return err
		}
	} else {
		sessionID = r.GetSessionId()
		kind = requestKindLabel(r)

		// Always show the full content of what will be approved/answered and
		// refuse to submit if writing the details fails.
		detailOut := stdout
		if *asJSON {
			detailOut = stderr
		}
		if werr := writeRequestDetail(detailOut, r); werr != nil {
			return fmt.Errorf("display request details: %w", werr)
		}

		payload, err = buildRequestAnswer(ctx, r, *option, *message, answersFlag, textFlag, *decline, stdin, detailOut)
		if err != nil {
			return err
		}
	}

	opID, err := prepareOp(*op, *asJSON, stderr)
	if err != nil {
		return err
	}
	callCtx, cancel := withOptionalTimeout(ctx, *timeout)
	defer cancel()
	body, _ := json.Marshal(payload)
	if _, err := cl.call(callCtx, "request.answer", opID, body); err != nil {
		return handleMutationError(opID, "'vandra requests'", err, *asJSON, stdout)
	}
	if *asJSON {
		out := map[string]any{
			"status":  "answered",
			"request": reqID,
			"op":      opID,
		}
		if sessionID != "" {
			out["session"] = sessionID
		}
		if kind != "" {
			out["kind"] = kind
		}
		return writeJSONLine(stdout, out)
	}
	_, err = fmt.Fprintf(stdout, "answered request %s\n", sanitizeTerminal(reqID, false))
	return err
}

func buildReplayAnswer(reqID, option, message string, answersFlag, textFlag []string, decline bool) (map[string]any, bool) {
	if len(answersFlag) > 0 || len(textFlag) > 0 {
		return nil, false
	}
	if option != "" && !decline {
		p := map[string]any{"requestId": reqID, "optionId": option}
		if message != "" {
			p["message"] = message
		}
		return p, true
	}
	if decline && option == "" {
		p := map[string]any{"requestId": reqID}
		if message != "" {
			p["message"] = message
		}
		return p, true
	}
	return nil, false
}

func buildRequestAnswer(ctx context.Context, r *apppb.Request, option, message string, answersFlag, textFlag []string, decline bool, stdin io.Reader, promptOut io.Writer) (map[string]any, error) {
	payload := map[string]any{"requestId": r.GetId()}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		if len(answersFlag) > 0 || len(textFlag) > 0 || decline {
			return nil, usageError("permission requests take --option ID (and optional --message)")
		}
		opts := k.Permission.GetOptions()
		chosen := option
		if chosen == "" {
			var err error
			chosen, err = promptPermissionOption(ctx, opts, bufio.NewReader(stdin), promptOut)
			if err != nil {
				return nil, err
			}
		}
		idx := slices.IndexFunc(opts, func(o *apppb.Option) bool { return o.GetId() == chosen })
		if idx < 0 {
			return nil, usageError(fmt.Sprintf("unknown option %q for request %s", sanitizeTerminal(chosen, false), sanitizeTerminal(r.GetId(), false)))
		}
		if k.Permission.GetInputTruncated() && !isRejectOption(opts[idx].GetKind()) {
			return nil, errors.New("cannot approve request with truncated tool input; inspect in full or choose a reject option")
		}
		payload["optionId"] = chosen
		if message != "" {
			payload["message"] = message
		}
		return payload, nil

	case *apppb.Request_Questions:
		if option != "" {
			return nil, usageError("question requests take --answer QID=VALUE, --text QID=TEXT, or --decline")
		}
		if decline {
			if len(answersFlag) > 0 || len(textFlag) > 0 {
				return nil, usageError("--decline cannot be combined with --answer or --text")
			}
			if message != "" {
				payload["message"] = message
			}
			return payload, nil
		}
		qs := k.Questions.GetQuestions()
		if len(answersFlag) == 0 && len(textFlag) == 0 {
			answers, declined, err := promptQuestionAnswers(ctx, qs, bufio.NewReader(stdin), promptOut)
			if err != nil {
				return nil, err
			}
			if declined {
				if message != "" {
					payload["message"] = message
				}
				return payload, nil
			}
			payload["answers"] = answers
			return payload, nil
		}
		if message != "" {
			return nil, usageError("--message is only valid when declining questions")
		}
		answers, err := parseQuestionFlags(qs, answersFlag, textFlag)
		if err != nil {
			return nil, err
		}
		payload["answers"] = answers
		return payload, nil

	case *apppb.Request_Secret:
		if decline && option == "" && len(answersFlag) == 0 && len(textFlag) == 0 {
			payload["optionId"] = "decline"
			return payload, nil
		}
		return nil, errors.New("secret requests cannot be answered with command-line flags; pass --decline to decline or answer in a private prompt")

	default:
		return nil, fmt.Errorf("request %s of kind %s is not supported by requests answer", sanitizeTerminal(r.GetId(), false), requestKindLabel(r))
	}
}

func isRejectOption(k apppb.OptionKind) bool {
	return k == apppb.OptionKind_OPTION_KIND_REJECT || k == apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP
}

func promptPermissionOption(ctx context.Context, opts []*apppb.Option, reader *bufio.Reader, out io.Writer) (string, error) {
	if len(opts) == 0 {
		return "", errors.New("permission request has no options")
	}
	numericIDs := hasNumericOptionID(opts)
	if numericIDs {
		if _, err := fmt.Fprint(out, "Choose option id: "); err != nil {
			return "", err
		}
	} else {
		if _, err := fmt.Fprint(out, "Choose option id or number: "); err != nil {
			return "", err
		}
	}
	line, err := readLineContext(ctx, reader)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", errors.New("no option chosen")
	}
	// Exact option ID always wins; numeric index is only accepted when no
	// option ID itself is numeric so a numeric reject ID can never be misread.
	if slices.ContainsFunc(opts, func(o *apppb.Option) bool { return o.GetId() == line }) {
		return line, nil
	}
	if !numericIDs {
		if idx, err := strconv.Atoi(line); err == nil && idx >= 1 && idx <= len(opts) {
			return opts[idx-1].GetId(), nil
		}
	}
	return line, nil
}

func promptQuestionAnswers(ctx context.Context, qs []*apppb.Question, reader *bufio.Reader, out io.Writer) ([]map[string]any, bool, error) {
	answers := make([]map[string]any, 0, len(qs))
	for _, q := range qs {
		if _, err := fmt.Fprintf(out, "Answer for %s (number/label, comma-separated if multiple, or 'decline'): ", sanitizeTerminal(q.GetId(), false)); err != nil {
			return nil, false, err
		}
		val, err := readLineContext(ctx, reader)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, false, err
			}
			return nil, false, errors.New("no answer given")
		}
		if strings.EqualFold(val, "decline") {
			return nil, true, nil
		}
		ans, err := resolveQuestionReply(q, val)
		if err != nil {
			return nil, false, err
		}
		answers = append(answers, ans)
	}
	return answers, false, nil
}

func resolveQuestionReply(q *apppb.Question, raw string) (map[string]any, error) {
	if raw == "" {
		return nil, usageError("empty answer for " + sanitizeTerminal(q.GetId(), false))
	}
	choices := q.GetChoices()
	matchChoice := func(token string) (string, bool) {
		if idx, err := strconv.Atoi(token); err == nil && idx >= 1 && idx <= len(choices) {
			return choices[idx-1].GetLabel(), true
		}
		for _, ch := range choices {
			if ch.GetLabel() == token {
				return ch.GetLabel(), true
			}
		}
		return "", false
	}
	if label, ok := matchChoice(raw); ok {
		return map[string]any{"questionId": q.GetId(), "choices": []string{label}}, nil
	}
	if q.GetMultiple() && strings.Contains(raw, ",") {
		var picked []string
		for part := range strings.SplitSeq(raw, ",") {
			label, ok := matchChoice(strings.TrimSpace(part))
			if !ok {
				return nil, usageError("unknown choice for " + sanitizeTerminal(q.GetId(), false) + ": " + sanitizeTerminal(strings.TrimSpace(part), false))
			}
			if !slices.Contains(picked, label) {
				picked = append(picked, label)
			}
		}
		return map[string]any{"questionId": q.GetId(), "choices": picked}, nil
	}
	if q.GetOther() {
		return map[string]any{"questionId": q.GetId(), "text": raw}, nil
	}
	return nil, usageError("answer for " + sanitizeTerminal(q.GetId(), false) + " must match one of its choices")
}

func parseQuestionFlags(qs []*apppb.Question, answersFlag, textFlag []string) ([]map[string]any, error) {
	byID := make(map[string]*apppb.Question, len(qs))
	for _, q := range qs {
		byID[q.GetId()] = q
	}
	picked := map[string][]string{}
	typed := map[string]string{}
	for _, item := range answersFlag {
		qid, val, ok := strings.Cut(item, "=")
		if !ok || qid == "" || val == "" {
			return nil, usageError("--answer must be QID=VALUE")
		}
		q, exists := byID[qid]
		if !exists {
			return nil, usageError("unknown question id: " + sanitizeTerminal(qid, false))
		}
		if slices.ContainsFunc(q.GetChoices(), func(ch *apppb.Choice) bool { return ch.GetLabel() == val }) {
			if slices.Contains(picked[qid], val) {
				return nil, usageError("duplicate choice for " + sanitizeTerminal(qid, false) + ": " + sanitizeTerminal(val, false))
			}
			picked[qid] = append(picked[qid], val)
		} else if q.GetOther() {
			if typed[qid] != "" {
				return nil, usageError("question answered twice: " + sanitizeTerminal(qid, false))
			}
			typed[qid] = val
		} else {
			return nil, usageError("no such choice for " + sanitizeTerminal(qid, false) + ": " + sanitizeTerminal(val, false))
		}
	}
	for _, item := range textFlag {
		qid, val, ok := strings.Cut(item, "=")
		if !ok || qid == "" || val == "" {
			return nil, usageError("--text must be QID=TEXT")
		}
		q, exists := byID[qid]
		if !exists {
			return nil, usageError("unknown question id: " + sanitizeTerminal(qid, false))
		}
		if !q.GetOther() {
			return nil, usageError(sanitizeTerminal(qid, false) + " does not accept typed text")
		}
		if typed[qid] != "" {
			return nil, usageError("question answered twice: " + sanitizeTerminal(qid, false))
		}
		typed[qid] = val
	}
	out := make([]map[string]any, 0, len(qs))
	for _, q := range qs {
		id := q.GetId()
		cs, t := picked[id], typed[id]
		if len(cs) == 0 && t == "" {
			return nil, usageError("missing answer for question: " + sanitizeTerminal(id, false))
		}
		if len(cs) > 0 && t != "" {
			return nil, usageError("pick choices or typed text for " + sanitizeTerminal(id, false) + ", not both")
		}
		if len(cs) > 1 && !q.GetMultiple() {
			return nil, usageError(sanitizeTerminal(id, false) + " accepts only one choice")
		}
		entry := map[string]any{"questionId": id}
		if len(cs) > 0 {
			entry["choices"] = cs
		} else {
			entry["text"] = t
		}
		out = append(out, entry)
	}
	return out, nil
}
