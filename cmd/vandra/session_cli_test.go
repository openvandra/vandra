package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type recordedCall struct {
	name string
	op   string
	body map[string]any
}

type fakeSessionBackend struct {
	calls   []recordedCall
	uploads []string
	handle  func(ctx context.Context, name, op string, body map[string]any) ([]byte, error)
	upload  func(ctx context.Context, path string) (string, string, error)
}

func (f *fakeSessionBackend) client(string) sessionClient {
	return sessionClient{
		call: func(ctx context.Context, name, op string, raw []byte) ([]byte, error) {
			var body map[string]any
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &body)
			}
			f.calls = append(f.calls, recordedCall{name: name, op: op, body: body})
			return f.handle(ctx, name, op, body)
		},
		upload: func(ctx context.Context, path string) (string, string, error) {
			f.uploads = append(f.uploads, path)
			if f.upload != nil {
				return f.upload(ctx, path)
			}
			return "upload/" + strings.Repeat("a", 64), "attached.txt", nil
		},
	}
}

func marshalProto(t *testing.T, msg proto.Message) []byte {
	t.Helper()
	b, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal %T: %v", msg, err)
	}
	return b
}

func requestsPage(t *testing.T, reqs ...*apppb.Request) []byte {
	return requestsPageMore(t, false, reqs...)
}

func requestsPageMore(t *testing.T, more bool, reqs ...*apppb.Request) []byte {
	t.Helper()
	type row struct {
		ID   string          `json:"id"`
		Data json.RawMessage `json:"data"`
	}
	rows := make([]row, 0, len(reqs))
	for _, r := range reqs {
		rows = append(rows, row{ID: r.GetId(), Data: marshalProto(t, r)})
	}
	b, err := json.Marshal(struct {
		Rows []row `json:"rows"`
		More bool  `json:"more,omitempty"`
	}{Rows: rows, More: more})
	if err != nil {
		t.Fatalf("marshal requests page: %v", err)
	}
	return b
}

func commandInputJSON(t *testing.T, cmd string) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Command string `json:"command"`
	}{Command: cmd})
	if err != nil {
		t.Fatalf("marshal command input: %v", err)
	}
	return string(b)
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := errors.AsType[*exitError](err); ok {
		return e.status
	}
	return 1
}

func TestSessionListAndReadStripControlChars(t *testing.T) {
	listed := &apppb.ListedSessions{
		Sessions: []*apppb.ListedSession{{
			Id:    "s1",
			Title: "Fix\x1b]52;c;bad\x07\u202ebug",
			Agent: "claude",
			State: apppb.SessionState_SESSION_STATE_IDLE,
			Cwd:   "/repo/a",
		}},
		NextCursor: "c2",
	}
	history := &apppb.SessionRead{
		Session: &apppb.MessageParty{Title: "T", Agent: "claude", Project: "p"},
		Turns: []*apppb.ReadTurn{
			{Role: "user", Text: "hi"},
			{Role: "assistant", Text: "ok\x1b[31mred\x1b[0m\u202e\nline2"},
		},
		Before: "b1",
	}
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "session.list":
				return marshalProto(t, listed), nil
			case "session.read":
				return marshalProto(t, history), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"list"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07\u202e") || !strings.Contains(out.String(), "Fixbug") || !strings.Contains(out.String(), "--cursor c2") {
		t.Fatalf("list human output = %q", out.String())
	}

	out.Reset()
	if err := sessionCommand(t.Context(), []string{"list", "--json"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("list --json: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07\u202e") {
		t.Fatalf("list json contains raw control chars: %q", out.String())
	}
	var listRes struct {
		Sessions []struct {
			ID, Agent, State string
		} `json:"sessions"`
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal(out.Bytes(), &listRes); err != nil || len(listRes.Sessions) != 1 || listRes.Sessions[0].ID != "s1" || listRes.Sessions[0].State != "idle" || listRes.NextCursor != "c2" {
		t.Fatalf("list json decoded = %+v (%v)", listRes, err)
	}

	out.Reset()
	if err := sessionCommand(t.Context(), []string{"read", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\u202e") || !strings.Contains(out.String(), "okred\nline2") || !strings.Contains(out.String(), "--before b1") {
		t.Fatalf("read human output = %q", out.String())
	}
}

func TestSessionReadMarksTruncatedSummary(t *testing.T) {
	history := &apppb.SessionRead{
		Session: &apppb.MessageParty{Title: "Long", Agent: "claude", Project: "p"},
		Turns: []*apppb.ReadTurn{
			{Role: "user", Text: "write report"},
			{Role: "assistant", Text: "intro … [cut, 540 more characters]"},
		},
	}
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "session.read" {
				return marshalProto(t, history), nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}

	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"read", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("read human: %v", err)
	}
	if !strings.Contains(strings.ToLower(out.String()), "truncated") {
		t.Fatalf("human output missing truncation notice: %q", out.String())
	}

	out.Reset()
	if err := sessionCommand(t.Context(), []string{"read", "--json", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("read --json: %v", err)
	}
	var res struct {
		Summary   bool `json:"summary"`
		Truncated bool `json:"truncated"`
		Turns     []struct {
			Role      string `json:"role"`
			Text      string `json:"text"`
			Truncated bool   `json:"truncated"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal read json: %v", err)
	}
	if !res.Summary || !res.Truncated || len(res.Turns) != 2 || res.Turns[0].Truncated || !res.Turns[1].Truncated {
		t.Fatalf("read json truncation flags = %+v", res)
	}
}

func TestSessionReadDoesNotPanicOnSimilarCutMarker(t *testing.T) {
	// Comma and "more" separated by a single space overlaps the marker prefix
	// and suffix; parsing must not slice out of bounds or flag it as truncated.
	history := &apppb.SessionRead{
		Session: &apppb.MessageParty{Title: "Edge", Agent: "claude", Project: "p"},
		Turns: []*apppb.ReadTurn{
			{Role: "assistant", Text: "example … [cut, more characters]"},
		},
	}
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "session.read" {
				return marshalProto(t, history), nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"read", "--json", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("read --json: %v", err)
	}
	var res struct {
		Truncated bool `json:"truncated"`
		Turns     []struct {
			Truncated bool `json:"truncated"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if res.Truncated || len(res.Turns) != 1 || res.Turns[0].Truncated {
		t.Fatalf("expected non-truncated result, got %+v", res)
	}
}

func TestSessionNewAndSendWithStdinFilesAndUncertainTimeout(t *testing.T) {
	// 1. session new with stdin + --file uses session.createWithFiles under an op.
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "session.createWithFiles" {
				return marshalProto(t, &apppb.CreatedSession{Id: "s-new", Uri: "vandra://n/sessions/s-new"}), nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
	var out, errOut bytes.Buffer
	err := sessionCommand(t.Context(), []string{"new", "--agent", "fake", "--file", "/tmp/a.txt", "--op", "op-create-1", "--json", "-"}, b.client, strings.NewReader("first prompt\n"), &out, &errOut)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if len(b.uploads) != 1 || len(b.calls) != 1 || b.calls[0].name != "session.createWithFiles" || b.calls[0].op != "op-create-1" {
		t.Fatalf("calls=%+v uploads=%+v", b.calls, b.uploads)
	}
	sess := b.calls[0].body["session"].(map[string]any)
	if sess["prompt"] != "first prompt" || sess["agent"] != "fake" {
		t.Fatalf("session payload = %+v", sess)
	}
	var created map[string]any
	if err := json.Unmarshal(out.Bytes(), &created); err != nil || created["id"] != "s-new" || created["op"] != "op-create-1" {
		t.Fatalf("new --json = %q (%v)", out.String(), err)
	}

	// 2. Server timeout (wrapped in ErrUncertain) -> exit code 5, no auto-retry, directs user to check first.
	b2 := &fakeSessionBackend{
		handle: func(_ context.Context, _ string, _ string, _ map[string]any) ([]byte, error) {
			return nil, fmt.Errorf("%w: timeout: the call took too long", node.ErrUncertain)
		},
	}
	out.Reset()
	errOut.Reset()
	err = sessionCommand(t.Context(), []string{"send", "--op", "op-send-9", "--json", "s1", "hello"}, b2.client, strings.NewReader(""), &out, &errOut)
	if got := exitCodeOf(err); got != exitUncertain {
		t.Fatalf("exit code = %d, err = %v (want %d)", got, err, exitUncertain)
	}
	if len(b2.calls) != 1 {
		t.Fatalf("auto-resent on timeout! calls = %d", len(b2.calls))
	}
	if !strings.Contains(err.Error(), "session read") || strings.Contains(err.Error(), "retry with --op") {
		t.Fatalf("uncertain error should direct user to check first, got %q", err.Error())
	}
	var uncertain map[string]any
	if err := json.Unmarshal(out.Bytes(), &uncertain); err != nil || uncertain["status"] != "uncertain" || uncertain["op"] != "op-send-9" {
		t.Fatalf("uncertain json = %q (%v)", out.String(), err)
	}

	// 3. Oversized stdin rejected before calling Node (exit code 2).
	b3 := &fakeSessionBackend{
		handle: func(_ context.Context, _ string, _ string, _ map[string]any) ([]byte, error) {
			t.Fatal("called Node for oversized prompt")
			return nil, nil
		},
	}
	err = sessionCommand(t.Context(), []string{"send", "s1", "-"}, b3.client, strings.NewReader(strings.Repeat("x", maxPromptBytes+1)), &out, &errOut)
	if exitCodeOf(err) != exitUsage {
		t.Fatalf("oversized stdin exit = %d (%v)", exitCodeOf(err), err)
	}
}

func TestSessionSendPreservesTrailingBlankLinesAndInterruptsStdin(t *testing.T) {
	// 1. Multiple trailing blank lines are preserved (at most one trailing line ending removed).
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "session.send" {
				return []byte("{}"), nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"send", "--op", "nl-1", "s1", "-"}, b.client, strings.NewReader("line1\n\n\n"), &out, &errOut); err != nil {
		t.Fatalf("send blank lines: %v", err)
	}
	if got := b.calls[0].body["text"]; got != "line1\n\n" {
		t.Fatalf("sent text = %q, want %q", got, "line1\n\n")
	}

	// 2. Cancelling ctx while waiting on stdin returns promptly instead of hanging.
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close(); _ = pr.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- sessionCommand(ctx, []string{"send", "s1", "-"}, b.client, pr, &out, &errOut)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel stdin err = %v, want context.Canceled", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("session send hung waiting on stdin after context cancel")
	}
}

func TestSessionCancelAndArchive(t *testing.T) {
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "turn.cancel":
				return []byte("{}"), nil
			case "session.archive":
				return marshalProto(t, &apppb.ArchiveResult{
					Cascaded: []*apppb.ArchiveResult_Descendant{{Id: "c1", Title: "Child"}},
				}), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"cancel", "--op", "c-1", "--json", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	var c map[string]any
	if err := json.Unmarshal(out.Bytes(), &c); err != nil || c["status"] != "cancelled" || c["op"] != "c-1" {
		t.Fatalf("cancel json = %q", out.String())
	}

	out.Reset()
	if err := sessionCommand(t.Context(), []string{"archive", "--cascade", "--op", "a-1", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if b.calls[1].body["cascade"] != true || !strings.Contains(out.String(), "cascaded c1") {
		t.Fatalf("archive call=%+v out=%q", b.calls[1], out.String())
	}
}
