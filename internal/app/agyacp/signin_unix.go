//go:build linux || darwin

package agyacp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	maxSignInCode   = 4 << 10
	maxSignInOutput = 64 << 10

	errSignInVerification = "account verification required"
	errSignInRejectedCode = "authorization code is invalid or expired"
	errSignInStart        = "could not start sign-in. Try again"
	errSignInExchange     = "could not complete authorization. Request a new code and try again"
)

var (
	ansiPattern          = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
	verificationRequired = regexp.MustCompile(`(?i)\baccount\s+verification\s+is\s+required\b`)
	rejectedCode         = regexp.MustCompile(`(?i)\b(?:invalid_grant|code (?:is |has )?(?:invalid|expired)|(?:invalid|expired) (?:authorization )?code)\b`)
)

// agy can echo the authorization code and tokens in diagnostics. Only a
// verified link following the verification prompt may leave this process.
func loginFailure(stderr *cappedBuffer, fallback, submitted string) *apppb.PluginAccountSignInResult {
	res := &apppb.PluginAccountSignInResult{Problem: fallback}
	if stderr.over {
		return res
	}
	message := ansiPattern.ReplaceAllString(stderr.buf.String(), "")
	if loc := verificationRequired.FindStringIndex(message); loc != nil {
		res.Problem = errSignInVerification
		for field := range strings.FieldsSeq(message[loc[1]:]) {
			if candidate := trimURLField(field); app.ValidProviderVerificationURL(candidate, submitted) {
				res.VerificationUrl = strings.Clone(candidate)
				break
			}
		}
	} else if rejectedCode.MatchString(message) {
		res.Problem = errSignInRejectedCode
	}
	return res
}

func signInProblem(ctx context.Context, err error) *apppb.PluginAccountSignInResult {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return &apppb.PluginAccountSignInResult{Problem: errSignInTimeout}
	default:
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}
	}
}

func (a *Agent) runSignInProcess(
	ctx context.Context,
	stagingDir string,
	stagingEnv []string,
	challenge func(context.Context, app.SignInChallenge) (string, error),
	extraFiles ...*os.File,
) *apppb.PluginAccountSignInResult {
	timeout := a.signInTimeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd, err := agentprocess.Command(a.cfg.Path, "login", "--no-browser")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInStart}
	}
	cmd.Dir = stagingDir
	cmd.Env = stagingEnv
	cmd.ExtraFiles = extraFiles
	stderr := &cappedBuffer{max: maxSignInOutput}
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInStart}
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw

	// Keep Linux Pdeathsig tied to a thread that lives until cmd.Wait finishes.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	tree, err := agentprocess.StartTied(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return &apppb.PluginAccountSignInResult{Problem: errSignInStart}
	}
	stop := context.AfterFunc(lctx, tree.Kill)
	defer stop()

	waitCh := make(chan bool, 1)
	go func() { waitCh <- cmd.Wait() == nil }()

	type urlEvent struct {
		url     string
		problem string
	}
	urlCh := make(chan urlEvent, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		url, problem := readSignInURL(pr)
		urlCh <- urlEvent{url: url, problem: problem}
		_, _ = io.Copy(io.Discard, pr)
	}()

	finish := func(waited bool) {
		_ = stdin.Close()
		tree.Kill()
		if !waited {
			<-waitCh
		}
		_ = pw.Close()
		<-readDone
		_ = pr.Close()
	}

	var code string
	// Wait has joined the stderr writer when finish returns.
	failed := func(fallback string) *apppb.PluginAccountSignInResult {
		if lctx.Err() != nil {
			return signInProblem(lctx, nil)
		}
		if fallback == errSignInInvalidURL {
			return &apppb.PluginAccountSignInResult{Problem: fallback}
		}
		return loginFailure(stderr, fallback, code)
	}

	var authURL string
	select {
	case ev := <-urlCh:
		if ev.problem != "" {
			finish(false)
			return failed(ev.problem)
		}
		authURL = ev.url
	case <-waitCh:
		finish(true)
		if ev := <-urlCh; ev.problem != "" {
			return failed(ev.problem)
		}
		return failed(errSignInStart)
	case <-lctx.Done():
		finish(false)
		return signInProblem(lctx, nil)
	}

	chCtx, chCancel := context.WithCancel(lctx)
	type codeEvent struct {
		code string
		err  error
	}
	codeCh := make(chan codeEvent, 1)
	go func() {
		deadline, _ := lctx.Deadline()
		c, cerr := challenge(chCtx, app.SignInChallenge{URL: authURL, Expires: deadline})
		codeCh <- codeEvent{code: c, err: cerr}
	}()

	var rawCode string
	select {
	case ce := <-codeCh:
		chCancel()
		if ce.err != nil {
			finish(false)
			if lctx.Err() != nil {
				return signInProblem(lctx, nil)
			}
			return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}
		}
		rawCode = ce.code
	case <-waitCh:
		chCancel()
		<-codeCh
		finish(true)
		return failed(errSignInStart)
	case <-lctx.Done():
		chCancel()
		<-codeCh
		finish(false)
		return signInProblem(lctx, nil)
	}

	code, ok := sanitizeSignInCode(rawCode)
	if !ok {
		finish(false)
		return &apppb.PluginAccountSignInResult{Problem: errSignInInvalidCode}
	}
	if _, err := io.WriteString(stdin, code+"\n"); err != nil {
		finish(false)
		return failed(errSignInExchange)
	}
	_ = stdin.Close()

	succeeded := <-waitCh
	finish(true)
	if !stop() || !succeeded {
		return failed(errSignInExchange)
	}
	return nil
}

// readSignInURL scans stdout up to maxSignInOutput bytes for the first URL
// line, strips ANSI escape codes and trailing punctuation, and validates it
// strictly as https://accounts.google.com/...
func readSignInURL(r io.Reader) (authURL, problem string) {
	br := bufio.NewReader(io.LimitReader(r, maxSignInOutput))
	for {
		line, err := br.ReadString('\n')
		for field := range strings.FieldsSeq(ansiPattern.ReplaceAllString(line, "")) {
			candidate := trimURLField(field)
			lower := strings.ToLower(candidate)
			if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
				continue
			}
			if !app.ValidProviderSignInURL(candidate) {
				return "", errSignInInvalidURL
			}
			return candidate, ""
		}
		if err != nil {
			return "", errSignInStart
		}
	}
}

func trimURLField(field string) string {
	return strings.TrimRight(strings.TrimLeft(field, `(<[{"'`), `.,;:!?)]}>"'`)
}

func sanitizeSignInCode(raw string) (string, bool) {
	code := strings.TrimSpace(raw)
	if code == "" || len(code) > maxSignInCode {
		return "", false
	}
	for _, r := range code {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return code, true
}
