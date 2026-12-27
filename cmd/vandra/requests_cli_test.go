package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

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
	// Full request details were printed to stderr in --json mode.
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
