package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

func sampleRequests(t *testing.T) ([]byte, string) {
	t.Helper()
	cmdInput := commandInputJSON(t, "go test ./...")
	page := requestsPage(t,
		&apppb.Request{
			Id:        "req-perm",
			SessionId: "s1",
			CreatedMs: 100,
			Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
				Tool:   "Bash",
				Title:  "Run\x1b]52;c;x\x07 build",
				Detail: "Needs write access",
				Input:  cmdInput,
				Options: []*apppb.Option{
					{Id: "allow", Label: "Allow once", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
					{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
				},
			}},
		},
		&apppb.Request{
			Id:        "req-q",
			SessionId: "s2",
			CreatedMs: 200,
			Kind: &apppb.Request_Questions{Questions: &apppb.Questions{
				Questions: []*apppb.Question{
					{
						Id:     "env",
						Header: "Target",
						Text:   "Which environment?",
						Choices: []*apppb.Choice{
							{Label: "Staging", Description: "Pre-prod"},
							{Label: "Prod", Description: "Production"},
						},
						Multiple: false,
						Other:    true,
					},
					{
						Id:     "checks",
						Header: "Checks",
						Text:   "Select checks",
						Choices: []*apppb.Choice{
							{Label: "Lint"},
							{Label: "Test"},
						},
						Multiple: true,
						Other:    false,
					},
				},
			}},
		},
		&apppb.Request{
			Id:        "req-sec",
			SessionId: "s1",
			CreatedMs: 300,
			Kind: &apppb.Request_Secret{Secret: &apppb.SecretRequest{
				Label:  "API Key",
				Reason: "Needed for deploy",
			}},
		},
	)
	return page, cmdInput
}

func TestRequestsListShowAndPermissionAnswer(t *testing.T) {
	page, cmdInput := sampleRequests(t)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return page, nil
			case "request.answer":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	// List filters by session and strips terminal control sequences.
	var out, errOut bytes.Buffer
	if err := requestsCommand(t.Context(), []string{"list", "--session", "s1"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") || !strings.Contains(out.String(), "Run build") || strings.Contains(out.String(), "req-q") {
		t.Fatalf("list output = %q", out.String())
	}

	// Show --json returns structured permission fields without raw control chars.
	out.Reset()
	if err := requestsCommand(t.Context(), []string{"show", "--json", "req-perm"}, b.client, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("show --json: %v", err)
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Fatalf("show json contains raw control chars: %q", out.String())
	}
	var shown struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		Permission struct {
			Tool  string `json:"tool"`
			Input string `json:"input"`
		} `json:"permission"`
	}
	if err := json.Unmarshal(out.Bytes(), &shown); err != nil || shown.ID != "req-perm" || shown.Kind != "permission" || shown.Permission.Tool != "Bash" || shown.Permission.Input != cmdInput {
		t.Fatalf("show json decoded = %+v (%v)", shown, err)
	}

	// Rejects unknown option ID before calling request.answer.
	b.calls = nil
	out.Reset()
	err := requestsCommand(t.Context(), []string{"answer", "--option", "bogus", "req-perm"}, b.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != exitUsage || len(b.calls) != 1 {
		t.Fatalf("bad option err=%v calls=%d", err, len(b.calls))
	}

	// Rejects any batch --all flag (no approve-all).
	b.calls = nil
	err = requestsCommand(t.Context(), []string{"answer", "--all"}, b.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != exitUsage || len(b.calls) != 0 {
		t.Fatalf("batch flag err=%v calls=%d", err, len(b.calls))
	}

	// Interactive permission answer shows full input before taking choice number "1".
	b.calls = nil
	out.Reset()
	errOut.Reset()
	err = requestsCommand(t.Context(), []string{"answer", "--op", "ans-1", "req-perm"}, b.client, strings.NewReader("1\n"), &out, &errOut)
	if err != nil {
		t.Fatalf("interactive permission answer: %v", err)
	}
	if !strings.Contains(out.String(), cmdInput) || !strings.Contains(out.String(), "Needs write access") {
		t.Fatalf("did not display full content before answering: %q", out.String())
	}
	if len(b.calls) != 2 || b.calls[1].name != "request.answer" || b.calls[1].op != "ans-1" || b.calls[1].body["optionId"] != "allow" {
		t.Fatalf("calls = %+v", b.calls)
	}
}

func TestRequestsListAndShowFailWhenTruncated(t *testing.T) {
	other := &apppb.Request{
		Id:        "req-other",
		SessionId: "s-other",
		CreatedMs: 10,
		Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool: "Bash", Title: "Other",
			Options: []*apppb.Option{{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT}},
		}},
	}
	page := requestsPageMore(t, true, other)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return page, nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}

	// Filtered list MUST error rather than claiming "no pending requests".
	var out, errOut bytes.Buffer
	err := requestsCommand(t.Context(), []string{"list", "--session", "s-missing"}, b.client, strings.NewReader(""), &out, &errOut)
	if err == nil || strings.Contains(out.String(), "no pending requests") {
		t.Fatalf("truncated list err=%v out=%q", err, out.String())
	}

	// Show of a missing ID when truncated MUST report truncation, not not_found.
	out.Reset()
	err = requestsCommand(t.Context(), []string{"show", "req-missing"}, b.client, strings.NewReader(""), &out, &errOut)
	if err == nil || strings.Contains(err.Error(), "not_found") || !strings.Contains(strings.ToLower(err.Error()), "truncated") {
		t.Fatalf("truncated show err=%v", err)
	}

	// An unparseable row in the collection marks the list incomplete rather than empty.
	badPage, _ := json.Marshal(struct {
		Rows []struct {
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		} `json:"rows"`
	}{Rows: []struct {
		ID   string          `json:"id"`
		Data json.RawMessage `json:"data"`
	}{{ID: "req-future", Data: json.RawMessage(`{"unknownFutureField":1}`)}}})
	bBad := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return badPage, nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
	out.Reset()
	err = requestsCommand(t.Context(), []string{"list"}, bBad.client, strings.NewReader(""), &out, &errOut)
	if err == nil || strings.Contains(out.String(), "no pending requests") ||
		!strings.Contains(strings.ToLower(err.Error()), "incomplete") ||
		strings.Contains(strings.ToLower(err.Error()), "truncated") {
		t.Fatalf("unparseable row list err=%v out=%q", err, out.String())
	}

	// Show of a missing ID when a row could not be decoded reports an
	// incomplete list rather than server pagination truncation or not_found.
	out.Reset()
	err = requestsCommand(t.Context(), []string{"show", "req-missing"}, bBad.client, strings.NewReader(""), &out, &errOut)
	if err == nil || strings.Contains(err.Error(), "not_found") ||
		!strings.Contains(strings.ToLower(err.Error()), "incomplete") ||
		strings.Contains(strings.ToLower(err.Error()), "truncated") {
		t.Fatalf("unparseable row show err=%v", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken stdout") }

func TestRequestsAnswerBlocksTruncatedApprovalAndWriteFailure(t *testing.T) {
	truncReq := &apppb.Request{
		Id:        "req-trunc",
		SessionId: "s1",
		CreatedMs: 100,
		Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool:           "Bash",
			Title:          "Large command",
			InputTruncated: true,
			Options: []*apppb.Option{
				{Id: "allow", Label: "Allow once", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
				{Id: "deny", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			},
		}},
	}
	page := requestsPage(t, truncReq)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return page, nil
			case "request.answer":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	// Approving truncated input MUST be refused without calling request.answer.
	var out, errOut bytes.Buffer
	err := requestsCommand(t.Context(), []string{"answer", "--option", "allow", "req-trunc"}, b.client, strings.NewReader(""), &out, &errOut)
	if err == nil || len(b.calls) != 1 {
		t.Fatalf("truncated allow err=%v calls=%d (must refuse)", err, len(b.calls))
	}

	// Rejecting truncated input remains allowed.
	b.calls = nil
	out.Reset()
	if err := requestsCommand(t.Context(), []string{"answer", "--option", "deny", "--op", "d-1", "req-trunc"}, b.client, strings.NewReader(""), &out, &errOut); err != nil || len(b.calls) != 2 {
		t.Fatalf("truncated deny err=%v calls=%d", err, len(b.calls))
	}

	// Detail write failure MUST abort before calling request.answer.
	normalPage, _ := sampleRequests(t)
	bNormal := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return normalPage, nil
			}
			t.Fatal("submitted request.answer despite failing to display details")
			return nil, nil
		},
	}
	if err := requestsCommand(t.Context(), []string{"answer", "--option", "allow", "req-perm"}, bNormal.client, strings.NewReader(""), failingWriter{}, &errOut); err == nil {
		t.Fatal("expected write failure error")
	}
}

func TestRequestsAnswerNumericOptionIDNotMisreadAsIndex(t *testing.T) {
	// Option 1 (index 1) has ID "2" (allow); Option 2 (index 2) has ID "1" (reject).
	// Typing "1" MUST pick ID "1" (reject), NEVER index 1 (allow).
	numReq := &apppb.Request{
		Id:        "req-num",
		SessionId: "s1",
		CreatedMs: 100,
		Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
			Tool:  "Bash",
			Title: "Numeric option IDs",
			Input: commandInputJSON(t, "echo hi"),
			Options: []*apppb.Option{
				{Id: "2", Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
				{Id: "1", Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			},
		}},
	}
	page := requestsPage(t, numReq)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return page, nil
			case "request.answer":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}
	var out, errOut bytes.Buffer
	if err := requestsCommand(t.Context(), []string{"answer", "--op", "num-1", "req-num"}, b.client, strings.NewReader("1\n"), &out, &errOut); err != nil {
		t.Fatalf("numeric option answer: %v", err)
	}
	if len(b.calls) != 2 || b.calls[1].body["optionId"] != "1" {
		t.Fatalf("typed '1' sent optionId=%v (want '1' Deny, not '2' Allow)", b.calls[1].body["optionId"])
	}
}

func TestRequestsAnswerInteractiveInterruptsOnCancel(t *testing.T) {
	page, _ := sampleRequests(t)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return page, nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close(); _ = pr.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	var out, errOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- requestsCommand(ctx, []string{"answer", "req-perm"}, b.client, pr, &out, &errOut)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel interactive err = %v, want context.Canceled", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("requests answer hung waiting on stdin after context cancel")
	}
}

func TestRequestsAnswerRefusesMissingIDEvenWithExplicitOp(t *testing.T) {
	// Even with an explicit --op, an ID absent from pending requests (such as a
	// guest review ID or already-closed request) must fail with not_found and
	// never submit request.answer.
	empty := requestsPage(t)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return empty, nil
			}
			t.Fatalf("must not call %s when request is absent from pending requests", name)
			return nil, nil
		},
	}

	var out, errOut bytes.Buffer
	err := requestsCommand(t.Context(), []string{"answer", "--op", "fresh-op", "--option", "allow", "review-1"}, b.client, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "not_found") || len(b.calls) != 1 {
		t.Fatalf("missing request with --op err=%v calls=%d", err, len(b.calls))
	}
}

func TestRequestsAnswerNumericQuestionChoiceLabelNotMisreadAsIndex(t *testing.T) {
	// Choice 1 has label "2", choice 2 has label "1".
	// Typing "1" must match label "1" rather than index 1 ("2").
	numQ := &apppb.Request{
		Id:        "req-numq",
		SessionId: "s1",
		CreatedMs: 100,
		Kind: &apppb.Request_Questions{Questions: &apppb.Questions{
			Questions: []*apppb.Question{{
				Id:   "pick",
				Text: "Choose one",
				Choices: []*apppb.Choice{
					{Label: "2"},
					{Label: "1"},
				},
			}},
		}},
	}
	page := requestsPage(t, numQ)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return page, nil
			case "request.answer":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}
	var out, errOut bytes.Buffer
	if err := requestsCommand(t.Context(), []string{"answer", "--op", "numq-1", "req-numq"}, b.client, strings.NewReader("1\n"), &out, &errOut); err != nil {
		t.Fatalf("numeric question choice: %v", err)
	}
	ans := b.calls[1].body["answers"].([]any)[0].(map[string]any)
	choices := ans["choices"].([]any)
	if len(choices) != 1 || choices[0] != "1" {
		t.Fatalf("typed '1' picked choices=%v (want ['1'], not ['2'])", choices)
	}
}

func TestRequestsAnswerQuestionsAndSecretAndUncertain(t *testing.T) {
	page, _ := sampleRequests(t)
	b := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			switch name {
			case "requests":
				return page, nil
			case "request.answer":
				return []byte("{}"), nil
			default:
				return nil, errors.New("unexpected " + name)
			}
		},
	}

	// Answer multi-question request via flags (typed free-text + multiple choices) with --json.
	var out, errOut bytes.Buffer
	err := requestsCommand(t.Context(), []string{
		"answer", "--op", "q-1", "--json",
		"--answer", "env=CustomEnv",
		"--answer", "checks=Lint",
		"--answer", "checks=Test",
		"req-q",
	}, b.client, strings.NewReader(""), &out, &errOut)
	if err != nil {
		t.Fatalf("questions answer: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || resp["status"] != "answered" || resp["kind"] != "questions" {
		t.Fatalf("questions json = %q (%v)", out.String(), err)
	}
	if !strings.Contains(errOut.String(), "Which environment?") {
		t.Fatalf("expected full questions on stderr in --json mode, got %q", errOut.String())
	}
	ans := b.calls[1].body["answers"].([]any)
	if len(ans) != 2 {
		t.Fatalf("answers = %+v", ans)
	}

	// Secret request cannot be answered with values via CLI flags, only declined.
	b.calls = nil
	out.Reset()
	err = requestsCommand(t.Context(), []string{"answer", "--option", "allow", "req-sec"}, b.client, strings.NewReader(""), &out, &errOut)
	if err == nil || len(b.calls) != 1 {
		t.Fatalf("secret non-decline err=%v calls=%d", err, len(b.calls))
	}
	b.calls = nil
	err = requestsCommand(t.Context(), []string{"answer", "--decline", "--op", "sec-1", "req-sec"}, b.client, strings.NewReader(""), &out, &errOut)
	if err != nil || b.calls[1].body["optionId"] != "decline" {
		t.Fatalf("secret decline err=%v calls=%+v", err, b.calls)
	}

	// Timeout on request.answer returns exit code 5 (uncertain) and does not auto-retry.
	bTimeout := &fakeSessionBackend{
		handle: func(_ context.Context, name, _ string, _ map[string]any) ([]byte, error) {
			if name == "requests" {
				return page, nil
			}
			return nil, errors.Join(node.ErrUncertain, context.DeadlineExceeded)
		},
	}
	out.Reset()
	err = requestsCommand(t.Context(), []string{"answer", "--option", "allow", "--op", "perm-u", "--json", "req-perm"}, bTimeout.client, strings.NewReader(""), &out, &errOut)
	if exitCodeOf(err) != exitUncertain || len(bTimeout.calls) != 2 {
		t.Fatalf("uncertain answer exit=%d calls=%d err=%v", exitCodeOf(err), len(bTimeout.calls), err)
	}

	// Interactive questions prompt supports numbered and comma-separated multiple answers.
	b.calls = nil
	out.Reset()
	err = requestsCommand(t.Context(), []string{"answer", "--op", "q-int", "req-q"}, b.client, strings.NewReader("1\n1,2\n"), &out, &errOut)
	if err != nil {
		t.Fatalf("interactive questions: %v", err)
	}
	ansInt := b.calls[1].body["answers"].([]any)
	if len(ansInt) != 2 {
		t.Fatalf("interactive answers = %+v", ansInt)
	}
}
