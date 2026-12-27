package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestProvidersListShowsLocalAgentAccountDetails(t *testing.T) {
	list, err := json.Marshal([]app.ProviderInfo{
		{
			ID:           "aaaaaaaaaaaaaaaaaaaaaaaaaa",
			Name:         "Work\x1b[31m",
			Kind:         "agent_account",
			Local:        true,
			Agent:        "agy-acp",
			Email:        "work@example.com",
			AccountLabel: "Google AI Pro",
			AccountState: "ready",
			Models:       []string{"gemini-2.5-pro"},
		},
		{
			ID:       "bbbbbbbbbbbbbbbbbbbbbbbbbb",
			Name:     "Relay",
			Kind:     "endpoint",
			BaseURL:  "https://relay.example",
			Dialects: []string{"anthropic.messages"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cli := providerClient{
		ask: func(_, req string) (string, error) {
			if req != "providers" {
				t.Fatalf("unexpected ask %q", req)
			}
			return string(list), nil
		},
	}
	if err := runProvidersIO(t.Context(), []string{"--dir", t.TempDir()}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatal(err)
	}
	got := stdout.String()
	if strings.Contains(got, "\x1b") {
		t.Fatalf("terminal escape not sanitized: %q", got)
	}
	for _, want := range []string{"agent_account", "agy-acp", "Google AI Pro", "work@example.com", "ready", "gemini-2.5-pro", "Relay"} {
		if !strings.Contains(got, want) {
			t.Fatalf("list output missing %q:\n%s", want, got)
		}
	}
}

func TestProvidersAddLocalAccountWithInteractiveSignInAndNoLogin(t *testing.T) {
	var savedID string
	var gotCode string
	cli := providerClient{
		call: func(_, name string, req []byte) ([]byte, error) {
			if name != "provider.save" {
				t.Fatalf("unexpected call %q", name)
			}
			var m apppb.SaveProvider
			if err := protojson.Unmarshal(req, &m); err != nil {
				t.Fatal(err)
			}
			if m.GetKind() != apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT || !m.GetLocal() || m.GetAgent() != "agy-acp" || m.GetName() != "Work" {
				t.Fatalf("unexpected save: %+v", &m)
			}
			savedID = m.GetId()
			return []byte("{}"), nil
		},
		stream: func(_ context.Context, _, name string, req []byte, input io.Reader, output io.Writer) error {
			if name != "provider.signIn" {
				t.Fatalf("unexpected stream %q", name)
			}
			var open apppb.ProviderSignIn
			if err := protojson.Unmarshal(req, &open); err != nil {
				t.Fatal(err)
			}
			if open.GetProvider() != savedID {
				t.Fatalf("signIn provider = %q, want %q", open.GetProvider(), savedID)
			}
			ev1, _ := protojson.Marshal(&apppb.ProviderSignInEvent{
				Event: &apppb.ProviderSignInEvent_Challenge{
					Challenge: &apppb.AgentSignInChallenge{Url: "https://accounts.google.com/o/oauth2/v2/auth?state=synthetic"},
				},
			})
			_, _ = output.Write(append(ev1, '\n'))
			line, err := bufio.NewReader(input).ReadString('\n')
			if err != nil {
				return err
			}
			var reply apppb.ProviderSignInReply
			if err := protojson.Unmarshal([]byte(line), &reply); err != nil {
				return err
			}
			gotCode = reply.GetCode()
			ev2, _ := protojson.Marshal(&apppb.ProviderSignInEvent{
				Event: &apppb.ProviderSignInEvent_Done{Done: &apppb.AgentSignInDone{SignedIn: true}},
			})
			_, _ = output.Write(append(ev2, '\n'))
			return nil
		},
	}

	var stdout, stderr bytes.Buffer
	if err := runProvidersIO(t.Context(), []string{"add", "--agent", "agy-acp", "--dir", t.TempDir(), "Work"}, strings.NewReader("synthetic-auth-code-123\n"), &stdout, &stderr, cli); err != nil {
		t.Fatal(err)
	}
	if savedID == "" || gotCode != "synthetic-auth-code-123" {
		t.Fatalf("savedID=%q gotCode=%q", savedID, gotCode)
	}
	if !strings.Contains(stdout.String(), "https://accounts.google.com/o/oauth2/v2/auth?state=synthetic") || !strings.Contains(stdout.String(), "Signed in.") {
		t.Fatalf("unexpected stdout:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), gotCode) || strings.Contains(stderr.String(), gotCode) {
		t.Fatalf("authorization code leaked to output")
	}

	// --no-login must not open provider.signIn.
	streamCalled := false
	cli.stream = func(context.Context, string, string, []byte, io.Reader, io.Writer) error {
		streamCalled = true
		return nil
	}
	stdout.Reset()
	if err := runProvidersIO(t.Context(), []string{"add", "--agent", "agy-acp", "--no-login", "--dir", t.TempDir(), "Work"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatal(err)
	}
	if streamCalled {
		t.Fatal("--no-login unexpectedly opened sign-in stream")
	}
}

func TestProvidersAddRejectsConflictingFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := runProvidersIO(t.Context(), []string{"add", "--agent", "agy-acp", "--url", "https://example.invalid", "Bad"}, strings.NewReader(""), &stdout, &stderr, providerClient{}); err == nil {
		t.Fatal("accepted --agent with --url")
	}
	if err := runProvidersIO(t.Context(), []string{"add", "--no-login", "Bad"}, strings.NewReader(""), &stdout, &stderr, providerClient{}); err == nil {
		t.Fatal("accepted --no-login without --agent")
	}
}

func TestProvidersRenameRemoveAndResolveErrors(t *testing.T) {
	rows := []app.ProviderInfo{
		{ID: "acct-1", Name: "Work", Kind: "agent_account", Local: true, Agent: "agy-acp", UpdatedMs: 123, KeyVersion: "kv-1"},
		{ID: "acct-2", Name: "Dup", Kind: "agent_account", Local: true, Agent: "agy-acp", UpdatedMs: 456, KeyVersion: "kv-2"},
		{ID: "acct-3", Name: "Dup", Kind: "agent_account", Local: true, Agent: "agy-acp", UpdatedMs: 789, KeyVersion: "kv-3"},
		{ID: "relay-1", Name: "Relay", Kind: "endpoint"},
	}
	rowsJSON, _ := json.Marshal(rows)

	var lastMethod string
	var lastBody []byte
	var nextCallErr error
	cli := providerClient{
		ask: func(_, _ string) (string, error) { return string(rowsJSON), nil },
		call: func(_, name string, req []byte) ([]byte, error) {
			lastMethod, lastBody = name, append([]byte(nil), req...)
			return []byte("{}"), nextCallErr
		},
	}

	var stdout, stderr bytes.Buffer
	// Rename by unique name preserves agent/kind/local.
	if err := runProvidersIO(t.Context(), []string{"rename", "--dir", t.TempDir(), "Work", "Work Renamed"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatal(err)
	}
	if lastMethod != "provider.save" {
		t.Fatalf("method = %q, want provider.save", lastMethod)
	}
	var saved apppb.SaveProvider
	if err := protojson.Unmarshal(lastBody, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.GetId() != "acct-1" || saved.GetName() != "Work Renamed" || saved.GetAgent() != "agy-acp" || !saved.GetLocal() || saved.GetKind() != apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT {
		t.Fatalf("unexpected rename save: %+v", &saved)
	}

	// Remove sends expected revision and surfaces busy rejections cleanly.
	nextCallErr = errors.New("busy: account has a running turn")
	if err := runProvidersIO(t.Context(), []string{"remove", "--dir", t.TempDir(), "acct-1"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("remove error = %v, want busy", err)
	}
	var del apppb.DeleteProvider
	if err := protojson.Unmarshal(lastBody, &del); err != nil {
		t.Fatal(err)
	}
	if del.GetId() != "acct-1" || del.GetExpected().GetUpdatedMs() != 123 || del.GetExpected().GetKeyVersion() != "kv-1" {
		t.Fatalf("unexpected delete payload: %+v", &del)
	}

	// Ambiguous name, missing account, and non-agent-account ID all fail clearly.
	nextCallErr = nil
	if err := runProvidersIO(t.Context(), []string{"remove", "--dir", t.TempDir(), "Dup"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("duplicate name err = %v", err)
	}
	if err := runProvidersIO(t.Context(), []string{"remove", "--dir", t.TempDir(), "missing"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil || !strings.Contains(err.Error(), "no local agent account") {
		t.Fatalf("missing err = %v", err)
	}
	if err := runProvidersIO(t.Context(), []string{"login", "--dir", t.TempDir(), "relay-1"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil || !strings.Contains(err.Error(), "not a local agent account") {
		t.Fatalf("non-agent-account err = %v", err)
	}
}

func TestProvidersLoginFailureReturnsSanitizedProblem(t *testing.T) {
	rowsJSON, _ := json.Marshal([]app.ProviderInfo{
		{ID: "acct-1", Name: "Work", Kind: "agent_account", Local: true, Agent: "agy-acp"},
	})
	cli := providerClient{
		ask: func(_, _ string) (string, error) { return string(rowsJSON), nil },
		stream: func(_ context.Context, _, _ string, _ []byte, _ io.Reader, output io.Writer) error {
			ev, _ := protojson.Marshal(&apppb.ProviderSignInEvent{
				Event: &apppb.ProviderSignInEvent_Done{Done: &apppb.AgentSignInDone{SignedIn: false, Problem: "account already signing in"}},
			})
			_, _ = output.Write(append(ev, '\n'))
			return nil
		},
	}
	var stdout, stderr bytes.Buffer
	err := runProvidersIO(t.Context(), []string{"login", "--dir", t.TempDir(), "Work"}, strings.NewReader(""), &stdout, &stderr, cli)
	if err == nil || !strings.Contains(err.Error(), "account already signing in") {
		t.Fatalf("login err = %v", err)
	}
}

func TestProviderVerificationLinkOnlyOnStdout(t *testing.T) {
	const problem = "account verification required"
	const link = "https://accounts.google.com/v3/signin/continue?state=synthetic&step=2"
	for _, tc := range []struct {
		name, url string
		show      bool
	}{
		{"verification", link, true},
		{"credential", link + "#refresh_token=synthetic", false},
		{"wrong host", "https://accounts.google.com.example.org/?state=synthetic", false},
		{"terminal escape", link + "\x1b[31m", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := providerClient{
				stream: func(_ context.Context, _, _ string, _ []byte, _ io.Reader, output io.Writer) error {
					ev, err := protojson.Marshal(&apppb.ProviderSignInEvent{
						Event: &apppb.ProviderSignInEvent_Done{Done: &apppb.AgentSignInDone{
							Problem: problem, VerificationUrl: tc.url,
						}},
					})
					if err != nil {
						return err
					}
					_, err = output.Write(append(ev, '\n'))
					return err
				},
			}
			var stdout, stderr bytes.Buffer
			err := runProviderSignIn(t.Context(), t.TempDir(), "acct-1", strings.NewReader(""), &stdout, &stderr, cli)
			if err == nil || err.Error() != problem || stderr.Len() != 0 {
				t.Fatal("expected only the fixed problem in the returned error and no diagnostics")
			}
			if tc.show && !strings.Contains(stdout.String(), link) || !tc.show && stdout.Len() != 0 {
				t.Fatal("expected only the trusted verification URL on stdout")
			}
		})
	}
}

func TestProviderSignInKeepsTheResultWhenThePromptEndsLater(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
	}{{"end of input", ""}, {"empty line", "\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				inR, inW := io.Pipe()
				cli := providerClient{
					stream: func(_ context.Context, _, _ string, _ []byte, _ io.Reader, output io.Writer) error {
						for _, ev := range []*apppb.ProviderSignInEvent{
							{Event: &apppb.ProviderSignInEvent_Challenge{Challenge: &apppb.AgentSignInChallenge{
								Url: "https://accounts.google.com/o/oauth2/v2/auth?state=synthetic",
							}}},
							{Event: &apppb.ProviderSignInEvent_Done{Done: &apppb.AgentSignInDone{SignedIn: true}}},
						} {
							frame, err := protojson.Marshal(ev)
							if err != nil {
								return err
							}
							if _, err := output.Write(append(frame, '\n')); err != nil {
								return err
							}
						}
						// The prompt ends after the result is read, while
						// the stream is still open.
						synctest.Wait()
						if tc.reply != "" {
							_, _ = io.WriteString(inW, tc.reply)
						}
						_ = inW.Close()
						time.Sleep(time.Second)
						return nil
					},
				}
				var stdout, stderr bytes.Buffer
				if err := runProviderSignIn(t.Context(), "", "acct-1", inR, &stdout, &stderr, cli); err != nil {
					t.Fatalf("signed in, but reported %v", err)
				}
				if !strings.Contains(stdout.String(), "Signed in.") {
					t.Fatalf("stdout = %q", stdout.String())
				}
			})
		})
	}
}

func TestProvidersRenameAndRemoveWriteFlagErrorsToStderr(t *testing.T) {
	for _, sub := range []string{"rename", "remove"} {
		var stdout, stderr bytes.Buffer
		err := runProvidersIO(t.Context(), []string{sub, "--unknown-flag"}, strings.NewReader(""), &stdout, &stderr, providerClient{})
		if err == nil {
			t.Fatalf("%s accepted unknown flag", sub)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), "unknown-flag") {
			t.Fatalf("%s flag error output: stdout=%q stderr=%q", sub, stdout.String(), stderr.String())
		}
	}
}

func TestProvidersLoginCancelWhileWaitingForCode(t *testing.T) {
	rowsJSON, _ := json.Marshal([]app.ProviderInfo{
		{ID: "acct-1", Name: "Work", Kind: "agent_account", Local: true, Agent: "agy-acp"},
	})
	challengeSent := make(chan struct{})
	streamClosed := make(chan struct{})
	cli := providerClient{
		ask: func(_, _ string) (string, error) { return string(rowsJSON), nil },
		stream: func(ctx context.Context, _, _ string, _ []byte, _ io.Reader, output io.Writer) error {
			defer close(streamClosed)
			ev, _ := protojson.Marshal(&apppb.ProviderSignInEvent{
				Event: &apppb.ProviderSignInEvent_Challenge{
					Challenge: &apppb.AgentSignInChallenge{Url: "https://accounts.google.com/o/oauth2/v2/auth?state=cancel"},
				},
			})
			_, _ = output.Write(append(ev, '\n'))
			close(challengeSent)
			<-ctx.Done()
			return ctx.Err()
		},
	}

	inR, inW := io.Pipe()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = inR.Close()
	})
	signCtx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runProvidersIO(signCtx, []string{"login", "--dir", t.TempDir(), "Work"}, inR, &stdout, &stderr, cli)
	}()

	<-challengeSent
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runProvidersIO hung waiting for code input after context cancel")
	}
	select {
	case <-streamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("sign-in stream was not torn down after cancel")
	}
}

func TestProviderVerificationWhileWaitingForInput(t *testing.T) {
	const link = "https://accounts.google.com/v3/signin/continue?state=synthetic"
	cli := providerClient{
		stream: func(_ context.Context, _, _ string, _ []byte, _ io.Reader, output io.Writer) error {
			_, err := io.WriteString(output, `{"challenge":{"url":"https://accounts.google.com/login"}}
{"done":{"problem":"account verification required","verificationUrl":"`+link+`"}}
`)
			return err
		},
	}
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var out, prompt bytes.Buffer
	err := runProviderSignIn(ctx, t.TempDir(), "acct-1", reader, &out, &prompt, cli)
	if !strings.HasSuffix(prompt.String(), "\n") {
		t.Fatal("early completion left the terminal prompt open")
	}
	if err == nil || err.Error() != "account verification required" || !strings.Contains(out.String(), link) {
		t.Fatal("verification failure should reach the terminal without waiting for a reply")
	}
}

func TestProvidersUseSwitchesSessionAccount(t *testing.T) {
	rowsJSON, _ := json.Marshal([]app.ProviderInfo{
		{ID: "acct-work-id", Name: "Work", Kind: "agent_account", Local: true, Agent: "agy-acp"},
	})
	var calls []*apppb.UpdateSession
	cli := providerClient{
		ask: func(_, _ string) (string, error) { return string(rowsJSON), nil },
		call: func(_, method string, req []byte) ([]byte, error) {
			if method != "session.update" {
				t.Fatalf("unexpected method %q", method)
			}
			var u apppb.UpdateSession
			if err := protojson.Unmarshal(req, &u); err != nil {
				t.Fatal(err)
			}
			calls = append(calls, &u)
			return []byte("{}"), nil
		},
	}

	var stdout, stderr bytes.Buffer
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "--model", "gemini-2.5-pro", "sess-123", "Work"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatalf("providers use Work: %v", err)
	}
	if len(calls) != 1 || calls[0].GetSessionId() != "sess-123" || calls[0].GetProvider() != "acct-work-id" || calls[0].GetModel() != "gemini-2.5-pro" || calls[0].Effort != nil {
		t.Fatalf("call 0 = %+v", calls[0])
	}
	if !strings.Contains(stdout.String(), "Switched session sess-123 to Work.") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	stdout.Reset()
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "sess-123", "default"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatalf("providers use default: %v", err)
	}
	if len(calls) != 2 || calls[1].GetSessionId() != "sess-123" || calls[1].Provider == nil || calls[1].GetProvider() != "" || calls[1].Model != nil {
		t.Fatalf("call 1 = %+v", calls[1])
	}
	if !strings.Contains(stdout.String(), "default sign-in") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestProvidersUseDisambiguatesOwnAndDefaultNames(t *testing.T) {
	rowsJSON, _ := json.Marshal([]app.ProviderInfo{
		{ID: "acct-own-id", Name: "own", Kind: "agent_account", Local: true, Agent: "agy-acp"},
		{ID: "acct-def-id", Name: "default", Kind: "agent_account", Local: true, Agent: "agy-acp"},
	})
	var calls []*apppb.UpdateSession
	cli := providerClient{
		ask: func(_, _ string) (string, error) { return string(rowsJSON), nil },
		call: func(_, method string, req []byte) ([]byte, error) {
			if method != "session.update" {
				t.Fatalf("unexpected method %q", method)
			}
			var u apppb.UpdateSession
			if err := protojson.Unmarshal(req, &u); err != nil {
				t.Fatal(err)
			}
			calls = append(calls, &u)
			return []byte("{}"), nil
		},
	}

	var stdout, stderr bytes.Buffer
	// 1. Account literally named "own" must select that account, NOT default sign-in.
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "sess-1", "own"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatalf("providers use own: %v", err)
	}
	if len(calls) != 1 || calls[0].GetProvider() != "acct-own-id" {
		t.Fatalf("own resolved to %+v, want acct-own-id", calls)
	}

	// 2. Bare "default" when an account is named "default" must fail with explicit disambiguation.
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "sess-1", "default"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil || !strings.Contains(err.Error(), "--default") || !strings.Contains(err.Error(), "acct-def-id") {
		t.Fatalf("ambiguous default err = %v, want disambiguation mentioning --default and acct-def-id", err)
	}

	// 3. --default unambiguously selects the agent's default sign-in.
	stdout.Reset()
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "--default", "sess-1"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatalf("providers use --default: %v", err)
	}
	if len(calls) != 2 || calls[1].Provider == nil || calls[1].GetProvider() != "" {
		t.Fatalf("--default call = %+v, want empty provider", calls[1])
	}

	// 4. Passing the account's ID unambiguously selects the account named "default".
	stdout.Reset()
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "sess-1", "acct-def-id"}, strings.NewReader(""), &stdout, &stderr, cli); err != nil {
		t.Fatalf("providers use acct-def-id: %v", err)
	}
	if len(calls) != 3 || calls[2].GetProvider() != "acct-def-id" {
		t.Fatalf("acct-def-id call = %+v, want acct-def-id", calls[2])
	}

	// 5. Combining --default with a positional target is rejected.
	if err := runProvidersIO(t.Context(), []string{"use", "--dir", t.TempDir(), "--default", "sess-1", "acct-def-id"}, strings.NewReader(""), &stdout, &stderr, cli); err == nil {
		t.Fatal("accepted --default with positional target")
	}
}
