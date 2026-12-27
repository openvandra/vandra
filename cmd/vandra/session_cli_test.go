package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
		sleep: func(ctx context.Context, _ time.Duration) error {
			return ctx.Err()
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
	}{Rows: rows})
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

func parseNDJSON(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("parse NDJSON line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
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

	out.Reset()
	if err := sessionCommand(t.Context(), []string{"read", "--json", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("read --json: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\u202e") {
		t.Fatalf("read json contains raw control chars: %q", out.String())
	}
	var readRes struct {
		Session string `json:"session"`
		Before  string `json:"before"`
		Turns   []struct {
			Role string `json:"role"`
			Text string `json:"text"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(out.Bytes(), &readRes); err != nil || readRes.Session != "s1" || readRes.Before != "b1" || len(readRes.Turns) != 2 || readRes.Turns[0].Role != "user" || readRes.Turns[1].Role != "assistant" {
		t.Fatalf("read json decoded = %+v (%v)", readRes, err)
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

	// 2. session send timeout produces ErrUncertain -> exit code 5 and NO auto-retry.
	b2 := &fakeSessionBackend{
		handle: func(_ context.Context, _ string, _ string, _ map[string]any) ([]byte, error) {
			return nil, errors.Join(node.ErrUncertain, context.DeadlineExceeded)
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

func TestSessionFollowReconnectsWithoutDuplicatesOrGaps(t *testing.T) {
	step := 0
	var seenCursors []string
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, body map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return requestsPage(t), nil
			case "session.follow":
				cur, _ := body["cursor"].(string)
				seenCursors = append(seenCursors, cur)
				step++
				switch step {
				case 1:
					return marshalProto(t, &apppb.SessionFollowed{
						Turns:   []*apppb.ReadTurn{{Role: "user", Text: "go"}},
						Live:    []*apppb.ReadTurn{{Role: "assistant", Text: "Hel"}},
						Running: true,
						Cursor:  "E.1.L.1",
					}), nil
				case 2:
					return marshalProto(t, &apppb.SessionFollowed{
						Live:    []*apppb.ReadTurn{{Role: "assistant", Text: "Hello world"}},
						Running: true,
						Cursor:  "E.1.L.2",
					}), nil
				case 3:
					return nil, errors.Join(node.ErrUncertain, errors.New("connection reset"))
				case 4:
					return marshalProto(t, &apppb.SessionFollowed{
						Turns:   []*apppb.ReadTurn{{Role: "assistant", Text: "Hello world"}},
						Running: false,
						Cursor:  "E.2.L.0",
					}), nil
				default:
					return nil, errors.New("unexpected extra follow")
				}
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	var out, errOut bytes.Buffer
	err := sessionCommand(t.Context(), []string{"follow", "s1"}, b.client, strings.NewReader(""), &out, &errOut)
	if err != nil {
		t.Fatalf("follow: %v", err)
	}
	// Cursor after disconnect MUST be the exact last processed cursor "E.1.L.2".
	if len(seenCursors) != 4 || seenCursors[2] != "E.1.L.2" || seenCursors[3] != "E.1.L.2" {
		t.Fatalf("cursors = %v", seenCursors)
	}
	// Live stream merged cleanly with finalized turn: "Hello world" appears once, never duplicated.
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "[user] go" || lines[1] != "[assistant] Hello world" {
		t.Fatalf("lines = %q", lines)
	}
	if !strings.Contains(errOut.String(), "reconnecting") {
		t.Fatalf("expected reconnect notice on stderr, got %q", errOut.String())
	}
}

func TestSessionFollowExits4OnPendingApprovalAndShowsFullInput(t *testing.T) {
	inputJSON := commandInputJSON(t, "rm -rf build && make")
	pendingReq := &apppb.Request{
		Id:        "req-1",
		SessionId: "s1",
		CreatedMs: 100,
		Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool:  "Bash",
			Title: "Run deploy",
			Input: inputJSON,
			Options: []*apppb.Option{
				{Id: "allow", Label: "Allow once", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
				{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			},
		}},
	}
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "session.follow":
				return marshalProto(t, &apppb.SessionFollowed{Running: true, Cursor: "E.1.L.0"}), nil
			case "requests":
				return requestsPage(t, pendingReq), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	var out, errOut bytes.Buffer
	err := sessionCommand(t.Context(), []string{"follow", "s1"}, b.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != exitApprovalPending {
		t.Fatalf("exit code = %d, err = %v (want %d)", exitCodeOf(err), err, exitApprovalPending)
	}
	got := out.String()
	if !strings.Contains(got, "req-1") || !strings.Contains(got, inputJSON) || !strings.Contains(got, "vandra requests answer req-1") {
		t.Fatalf("approval output missing full detail: %q", got)
	}

	// JSON mode emits structured approval event and exits 4.
	out.Reset()
	err = sessionCommand(t.Context(), []string{"follow", "--json", "s1"}, b.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != exitApprovalPending {
		t.Fatalf("json exit code = %d", exitCodeOf(err))
	}
	events := parseNDJSON(t, out.Bytes())
	if len(events) != 1 || events[0]["type"] != "approval" {
		t.Fatalf("json approval events = %+v", events)
	}
	reqObj := events[0]["request"].(map[string]any)
	permObj := reqObj["permission"].(map[string]any)
	if reqObj["id"] != "req-1" || permObj["tool"] != "Bash" || permObj["input"] != inputJSON {
		t.Fatalf("approval request fields = %+v", reqObj)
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

func TestSessionSendFollowCapturesPreCursorAndStopsOnPermanentRefusal(t *testing.T) {
	// 1. send --follow captures cursor before sending, then follows from that cursor.
	follows := 0
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, body map[string]any) ([]byte, error) {
			switch name {
			case "session.follow":
				follows++
				if follows == 1 {
					return marshalProto(t, &apppb.SessionFollowed{Running: false, Cursor: "PRE.5.L.0"}), nil
				}
				if body["cursor"] != "PRE.5.L.0" {
					t.Errorf("follow cursor = %v, want PRE.5.L.0", body["cursor"])
				}
				return marshalProto(t, &apppb.SessionFollowed{
					Turns: []*apppb.ReadTurn{
						{Role: "user", Text: "ping"},
						{Role: "assistant", Text: "pong"},
					},
					Running: false,
					Cursor:  "PRE.7.L.0",
				}), nil
			case "session.send":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}
	var out, errOut bytes.Buffer
	if err := sessionCommand(t.Context(), []string{"send", "--follow", "--op", "sf-1", "--json", "s1", "ping"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("send --follow: %v", err)
	}
	events := parseNDJSON(t, out.Bytes())
	if len(events) != 4 ||
		events[0]["type"] != "sent" ||
		events[1]["type"] != "turn" || events[1]["role"] != "user" || events[1]["text"] != "ping" ||
		events[2]["type"] != "turn" || events[2]["role"] != "assistant" || events[2]["text"] != "pong" ||
		events[3]["type"] != "done" || events[3]["running"] != false {
		t.Fatalf("send --follow events = %+v", events)
	}

	// 2. Permanent refusal (not_found:) stops immediately without reconnecting.
	bRefuse := &fakeSessionBackend{
		handle: func(_ context.Context, _ string, _ string, _ map[string]any) ([]byte, error) {
			return nil, errors.New("not_found: no such session")
		},
	}
	out.Reset()
	err := sessionCommand(t.Context(), []string{"follow", "missing"}, bRefuse.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != 1 || len(bRefuse.calls) != 1 {
		t.Fatalf("refusal follow err=%v calls=%d", err, len(bRefuse.calls))
	}
}
