package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	// maxFollowWaitSec matches internal/app's maxFollowWait (60s).
	maxFollowWaitSec = 60
	// startCursor forces session.follow to return from head.Start on a
	// newly created session without waiting.
	startCursor = "AQ.0.AA.0"

	reconnectInitialBackoff = 250 * time.Millisecond
	reconnectMaxBackoff     = 5 * time.Second
)

type followOptions struct {
	sessionID string
	cursor    string
	fromStart bool
	wait      time.Duration
	asJSON    bool
}

func runSessionFollow(ctx context.Context, args []string, makeClient func(string) sessionClient, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("session follow", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", defaultDir(), "directory of the running Node")
	cursor := fl.String("cursor", "", "cursor from a previous follow to resume without gaps")
	wait := fl.Duration("wait", 0, "maximum total time to follow (0 for no limit)")
	asJSON := fl.Bool("json", false, "print NDJSON events")
	pos, err := parseInterspersed(fl, args)
	if err != nil {
		return flagError(err)
	}
	if len(pos) != 1 || *wait < 0 {
		return usageError("usage: vandra session follow [--dir DIR] [--cursor CURSOR] [--wait DURATION] [--json] <session>")
	}
	return followSessionCLI(ctx, makeClient(*dir), followOptions{
		sessionID: pos[0],
		cursor:    *cursor,
		wait:      *wait,
		asJSON:    *asJSON,
	}, stdout, stderr)
}

// followSessionCLI follows a session using the Node's event-driven
// session.follow wait until the turn finishes (exit 0) or pauses for a
// pending approval/question request (exit 4). Reconnects resume from
// the last processed cursor without duplicates or gaps.
func followSessionCLI(ctx context.Context, cl sessionClient, opts followOptions, stdout, stderr io.Writer) error {
	followCtx, cancel := withOptionalTimeout(ctx, opts.wait)
	defer cancel()

	cursor := opts.cursor
	suppressInitialReset := false
	if opts.fromStart && cursor == "" {
		cursor = startCursor
		suppressInitialReset = true
	}

	var live liveTracker
	backoff := reconnectInitialBackoff
	initial := true
	for {
		waitSec := uint32(0)
		if !initial {
			waitSec = nextFollowWaitSec(followCtx)
		}
		resp, err := queryFollow(followCtx, cl, opts.sessionID, cursor, waitSec)
		if err != nil {
			if followCtx.Err() != nil {
				live.finishLine(stdout)
				return followCtx.Err()
			}
			if !isTransientFollowError(err) {
				live.finishLine(stdout)
				return err
			}
			if !opts.asJSON {
				_, _ = fmt.Fprintf(stderr, "disconnected (%s); reconnecting...\n", sanitizeTerminal(err.Error(), false))
			}
			if serr := cl.sleep(followCtx, backoff); serr != nil {
				live.finishLine(stdout)
				return serr
			}
			backoff = min(backoff*2, reconnectMaxBackoff)
			initial = true
			continue
		}
		backoff = reconnectInitialBackoff
		initial = false

		if resp.GetStartedOver() && !suppressInitialReset {
			live.reset(stdout)
			if opts.asJSON {
				if err := writeJSONLine(stdout, map[string]any{
					"type":   "reset",
					"cursor": resp.GetCursor(),
				}); err != nil {
					return err
				}
			} else {
				_, _ = fmt.Fprintln(stderr, "conversation transcript reset; continuing from start")
			}
		}
		suppressInitialReset = false

		for _, t := range resp.GetTurns() {
			if opts.asJSON {
				if err := writeJSONLine(stdout, map[string]any{
					"type":   "turn",
					"role":   t.GetRole(),
					"text":   t.GetText(),
					"cursor": resp.GetCursor(),
				}); err != nil {
					return err
				}
			} else {
				live.emitTurn(stdout, t.GetRole(), t.GetText())
			}
		}

		// Advance cursor only after all turns in this batch were emitted.
		if resp.GetCursor() != "" {
			cursor = resp.GetCursor()
		}

		if len(resp.GetLive()) > 0 {
			if opts.asJSON {
				if live.changedJSON(resp.GetLive()) {
					items := make([]map[string]string, 0, len(resp.GetLive()))
					for _, l := range resp.GetLive() {
						items = append(items, map[string]string{"role": l.GetRole(), "text": l.GetText()})
					}
					if err := writeJSONLine(stdout, map[string]any{
						"type":   "live",
						"items":  items,
						"cursor": cursor,
					}); err != nil {
						return err
					}
				}
			} else {
				live.emitLive(stdout, resp.GetLive())
			}
		}

		// Drain remaining finalized transcript items immediately before waiting.
		if resp.GetMore() {
			initial = true
			continue
		}

		if !resp.GetRunning() {
			live.finishLine(stdout)
			if opts.asJSON {
				return writeJSONLine(stdout, map[string]any{
					"type":    "done",
					"session": opts.sessionID,
					"running": false,
					"cursor":  cursor,
				})
			}
			return nil
		}

		// Check whether the running turn is paused waiting on a request.
		pending, perr := fetchPendingRequests(followCtx, cl, opts.sessionID)
		if perr == nil && len(pending) > 0 {
			live.finishLine(stdout)
			req := pending[0]
			if opts.asJSON {
				_ = writeJSONLine(stdout, map[string]any{
					"type":    "approval",
					"session": opts.sessionID,
					"cursor":  cursor,
					"request": requestToJSON(req),
				})
			} else {
				writeRequestDetail(stdout, req)
				_, _ = fmt.Fprintf(stdout, "Answer with: vandra requests answer %s\n", sanitizeTerminal(req.GetId(), false))
			}
			return &exitError{
				status: exitApprovalPending,
				err:    fmt.Errorf("waiting for approval on request %s", sanitizeTerminal(req.GetId(), false)),
			}
		}
	}
}

func queryFollow(ctx context.Context, cl sessionClient, sessionID, cursor string, waitSec uint32) (*apppb.SessionFollowed, error) {
	req := map[string]any{"session": sessionID}
	if cursor != "" {
		req["cursor"] = cursor
	}
	if waitSec > 0 {
		req["wait"] = waitSec
	}
	body, _ := json.Marshal(req)
	answer, err := cl.call(ctx, "session.follow", "", body)
	if err != nil {
		return nil, err
	}
	var out apppb.SessionFollowed
	if err := protojson.Unmarshal(answer, &out); err != nil {
		return nil, errors.New("invalid follow answer from Node")
	}
	return &out, nil
}

func nextFollowWaitSec(ctx context.Context) uint32 {
	if deadline, ok := ctx.Deadline(); ok {
		rem := time.Until(deadline)
		if rem <= 0 {
			return 0
		}
		sec := uint32(rem / time.Second)
		if sec == 0 {
			return 1
		}
		return min(sec, maxFollowWaitSec)
	}
	return maxFollowWaitSec
}

// isTransientFollowError reports whether a follow failure came from a
// dropped/unavailable Node connection rather than a semantic API refusal.
func isTransientFollowError(err error) bool {
	if errors.Is(err, node.ErrUncertain) {
		return true
	}
	msg := err.Error()
	for _, code := range []string{"invalid:", "not_found:", "forbidden:", "unsupported:", "upgrade_required:"} {
		if strings.HasPrefix(msg, code) {
			return false
		}
	}
	return true
}

// liveTracker streams live text deltas in human mode and avoids
// double-printing when the same text commits to finalized turns.
type liveTracker struct {
	role     string
	printed  string
	openLine bool
	lastJSON string
}

func (l *liveTracker) changedJSON(items []*apppb.ReadTurn) bool {
	b, _ := json.Marshal(items)
	s := string(b)
	if s == l.lastJSON {
		return false
	}
	l.lastJSON = s
	return true
}

func (l *liveTracker) emitLive(w io.Writer, items []*apppb.ReadTurn) {
	if len(items) == 0 {
		return
	}
	last := items[len(items)-1]
	role := sanitizeTerminal(last.GetRole(), false)
	text := sanitizeTerminal(last.GetText(), true)
	if text == "" {
		return
	}
	if l.openLine && role == l.role && strings.HasPrefix(text, l.printed) {
		delta := text[len(l.printed):]
		if delta != "" {
			_, _ = io.WriteString(w, delta)
			l.printed = text
		}
		return
	}
	l.finishLine(w)
	_, _ = fmt.Fprintf(w, "[%s] %s", role, text)
	l.role = role
	l.printed = text
	l.openLine = true
}

func (l *liveTracker) emitTurn(w io.Writer, role, text string) {
	r := sanitizeTerminal(role, false)
	t := sanitizeTerminal(text, true)
	if l.openLine && r == l.role {
		if t == l.printed {
			l.finishLine(w)
			return
		}
		if strings.HasPrefix(t, l.printed) {
			_, _ = io.WriteString(w, t[len(l.printed):])
			l.finishLine(w)
			return
		}
	}
	l.finishLine(w)
	printTurn(w, r, t)
}

func (l *liveTracker) finishLine(w io.Writer) {
	if l.openLine {
		_, _ = io.WriteString(w, "\n")
		l.openLine = false
		l.role = ""
		l.printed = ""
	}
}

func (l *liveTracker) reset(w io.Writer) {
	l.finishLine(w)
	l.lastJSON = ""
}
