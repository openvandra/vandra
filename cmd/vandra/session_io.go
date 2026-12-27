package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

const (
	// exitUsage is returned for invalid CLI arguments or flags.
	exitUsage = 2
	// exitUncertain is returned when a mutating command times out or loses
	// its connection after sending; check state before taking further action.
	exitUncertain = 5

	// maxPromptBytes matches internal/app's maxPrompt (64 KiB).
	maxPromptBytes = 64 << 10
	// maxAttachmentsPerMsg matches internal/app's maxAttachments.
	maxAttachmentsPerMsg = 16
)

type sessionClient struct {
	call   func(ctx context.Context, name, op string, body []byte) ([]byte, error)
	upload func(ctx context.Context, path string) (blob, name string, err error)
}

func localSessionClient(dir string) sessionClient {
	return sessionClient{
		call: func(ctx context.Context, name, op string, body []byte) ([]byte, error) {
			return node.CallOpContext(ctx, dir, name, op, body)
		},
		upload: func(ctx context.Context, path string) (string, string, error) {
			return node.UploadFile(ctx, dir, path)
		},
	}
}

func sessionStateLabel(s apppb.SessionState) string {
	switch s {
	case apppb.SessionState_SESSION_STATE_IDLE:
		return "idle"
	case apppb.SessionState_SESSION_STATE_RUNNING:
		return "working"
	default:
		return strings.ToLower(strings.TrimPrefix(s.String(), "SESSION_STATE_"))
	}
}

func printTurn(w io.Writer, role, text string) {
	r := sanitizeTerminal(role, false)
	t := sanitizeTerminal(text, true)
	if strings.Contains(t, "\n") {
		_, _ = fmt.Fprintf(w, "[%s]\n%s\n", r, t)
		return
	}
	_, _ = fmt.Fprintf(w, "[%s] %s\n", r, t)
}

func prepareOp(op string, asJSON bool, stderr io.Writer) (string, error) {
	if op != "" {
		if !app.ValidOp(op) {
			return "", usageError("an --op is 1 to 64 letters, digits, '.', '-' or '_'")
		}
		return op, nil
	}
	op = drawOp()
	if !asJSON {
		_, _ = fmt.Fprintln(stderr, "op "+op)
	}
	return op, nil
}

func handleMutationError(op, checkCmd string, err error, asJSON bool, stdout io.Writer) error {
	if errors.Is(err, node.ErrUncertain) {
		if asJSON {
			_ = writeJSONLine(stdout, map[string]any{
				"status": "uncertain",
				"op":     op,
				"error":  err.Error(),
			})
		}
		return &exitError{
			status: exitUncertain,
			err:    fmt.Errorf("outcome uncertain (op %s): %w; check state with %s before taking further action", op, err, checkCmd),
		}
	}
	return err
}

func withOptionalTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func readPromptText(ctx context.Context, arg string, stdin io.Reader) (string, error) {
	if arg != "-" {
		if len(arg) > maxPromptBytes {
			return "", usageError("message exceeds 64 KiB")
		}
		return arg, nil
	}
	b, err := readStdinContext(ctx, stdin, maxPromptBytes+1)
	if err != nil {
		return "", err
	}
	if len(b) > maxPromptBytes {
		return "", usageError("message from standard input exceeds 64 KiB")
	}
	// Strip at most one trailing line ending so piped commands stay natural
	// while preserving intentional trailing blank lines.
	s := string(b)
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2], nil
	}
	return strings.TrimSuffix(s, "\n"), nil
}

func readStdinContext(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(r, limit))
		ch <- result{b: b, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res.b, res.err
	}
}

func readLineContext(ctx context.Context, r *bufio.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- result{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.err != nil && (!errors.Is(res.err, io.EOF) || len(res.line) == 0) {
			return "", res.err
		}
		return strings.TrimSpace(res.line), nil
	}
}

// parseInterspersed parses flags mixed before or after positional args,
// stopping flag parsing after "--" and treating bare "-" as positional.
func parseInterspersed(fl *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if args[0] == "--" {
			pos = append(pos, args[1:]...)
			break
		}
		if args[0] == "-" || !strings.HasPrefix(args[0], "-") {
			pos = append(pos, args[0])
			args = args[1:]
			continue
		}
		if err := fl.Parse(args); err != nil {
			return nil, err
		}
		if fl.NArg() == 0 {
			break
		}
		rest := fl.Args()
		consumed := len(args) - len(rest)
		if consumed > 0 && args[consumed-1] == "--" {
			pos = append(pos, rest...)
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	return pos, nil
}

func usageError(msg string) error {
	return &exitError{status: exitUsage, err: errors.New(msg)}
}

func flagError(err error) error {
	return &exitError{status: exitUsage, err: err}
}

func writeJSONLine(out io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	printable, err := apiclient.Printable(raw)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, printable)
	return err
}

// sanitizeTerminal removes ANSI escape sequences and all control/format
// characters so untrusted agent or session text cannot act on a terminal.
func sanitizeTerminal(s string, keepNewlines bool) string {
	stripped := stripANSI(s)
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			if keepNewlines {
				return '\n'
			}
			return ' '
		case r == '\t':
			if keepNewlines {
				return '\t'
			}
			return ' '
		case r == '\r':
			if keepNewlines {
				return -1
			}
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, stripped)
}

// stripANSI removes CSI, OSC, and 2-byte ESC sequences before rune-level
// control stripping so escape parameters do not leak into output.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
		case ']':
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j
		default:
			i += 2
		}
	}
	return b.String()
}
