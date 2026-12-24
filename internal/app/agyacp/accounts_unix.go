//go:build linux || darwin

package agyacp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	oauthTokenFile  = "antigravity-oauth-token"
	maxSignInURL    = 2048
	maxSignInCode   = 4 << 10
	maxSignInOutput = 64 << 10
	maxStatusOutput = 32 << 10

	// Allowlisted fixed error strings for structured sign-in. Raw agy output,
	// URLs, authorization codes, and credential paths are never included.
	errSignInCanceled        = "sign-in canceled"
	errSignInTimeout         = "sign-in timed out"
	errSignInFailed          = "sign-in failed"
	errSignInInvalidURL      = "invalid sign-in URL"
	errSignInAlreadyIsolated = "isolated home is already signed in"
	errSignInNoCredFile      = "sign-in did not write an isolated credential file"
	errSignInDefaultChanged  = "default sign-in changed during login; aborted to avoid overwriting it"
	errSignInDifferentEmail  = "signed in with a different email; keeping the existing login"
	errSignInMissingEmail    = "re-login requires a known email; delete and recreate this account"
	errSignInInvalidCode     = "invalid authorization code"
	errSignInBusy            = "account sign-in already in progress"
)

// homeSymlinks are top-level entries from the real home symlinked into an
// added account's isolated HOME when present. Never includes .gemini or Library.
var homeSymlinks = []string{
	".ssh", ".gitconfig", ".git-credentials", ".gitignore_global", ".gnupg",
	".npmrc", ".yarnrc", ".yarnrc.yml", ".bunfig.toml", ".nvm", ".fnm", ".volta", ".bun",
	".netrc", ".pypirc", ".curlrc", ".docker", ".kube", ".aws", ".m2", ".gradle",
	".cargo", ".rustup", ".asdf", ".tool-versions",
}

// configSymlinks are subdirectories under ~/.config symlinked into an added
// account's isolated ~/.config when present. Never includes gemini, antigravity,
// google*, gcloud, or vandra.
var configSymlinks = []string{
	"git", "gh", "npm", "pnpm", "yarn", "pip", "uv", "mise", "go", "nix", "jj",
}

// AgentAccounts declares that this plugin supports local isolated accounts on
// Linux and macOS.
func (a *Agent) AgentAccounts() bool { return true }

// AccountPlanLimits reads the plan usage of the account named by p (or the
// default login when p is nil).
func (a *Agent) AccountPlanLimits(ctx context.Context, p *app.Provider, afterTurn bool) ([]*apppb.LimitWindow, error) {
	rt, err := a.runtimeFor(ctx, p)
	if err != nil {
		return nil, err
	}
	return rt.plan.PlanLimits(ctx, afterTurn)
}

func (a *Agent) runtimeFor(ctx context.Context, p *app.Provider) (*accountRuntime, error) {
	id, err := accountIDOf(p)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return a.defaultRT, nil
	}
	return a.runtimeForID(ctx, id)
}

func (a *Agent) runtimeForReattach(ctx context.Context, p *app.Provider) (*accountRuntime, error) {
	id, err := accountIDOf(p)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return a.defaultRT, nil
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("agy-acp: agent is closed")
	}
	rt := a.accounts[id]
	a.mu.Unlock()
	if rt != nil {
		return rt, nil
	}
	// Do not recreate a deleted account directory on reattach.
	exists, err := verifyRealDirChain(a.dir, "accounts", id)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, app.ErrNoTurn
	}
	return a.runtimeForID(ctx, id)
}

func (a *Agent) runtimeForID(_ context.Context, id string) (*accountRuntime, error) {
	if !uri.ValidID(id) {
		return nil, errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return nil, errors.New("agy-acp: plugin directory not configured")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("agy-acp: agent is closed")
	}
	if rt := a.accounts[id]; rt != nil {
		a.mu.Unlock()
		return rt, nil
	}
	a.mu.Unlock()

	acctDir, acctHome, settingsDir, wrapperBin, err := a.prepareAccountHome(id, a.wrapOS == "darwin")
	if err != nil {
		return nil, err
	}
	planEnv := a.accountEnv(acctHome, "")
	acpEnv := a.accountEnv(acctHome, wrapperBin)
	rt, err := a.newRuntime(
		context.Background(),
		id,
		acctDir,
		acctHome,
		settingsDir,
		acpEnv,
		planEnv,
		filepath.Join(acctDir, accountKeptFile),
		a.holdKey(id),
		true,
	)
	if err != nil {
		return nil, err
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		rt.close()
		return nil, errors.New("agy-acp: agent is closed")
	}
	if existing := a.accounts[id]; existing != nil {
		a.mu.Unlock()
		rt.close()
		return existing, nil
	}
	a.accounts[id] = rt
	a.mu.Unlock()
	return rt, nil
}

// AccountProbe checks whether the isolated account is signed in, updates its
// email, and when discover is true learns its tier and model catalog.
func (a *Agent) AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	if !uri.ValidID(providerID) {
		return nil, errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return nil, errors.New("agy-acp: plugin directory not configured")
	}
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, errors.New("agy-acp: agent is closed")
	}

	exists, err := verifyRealDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return nil, err
	}
	if !exists {
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}
	acctDir := filepath.Join(a.dir, "accounts", providerID)
	acctHome := filepath.Join(acctDir, "home")
	settingsDir := filepath.Join(acctHome, ".gemini", "antigravity-cli")

	tokExists, tokSize, err := lstatTokenFile(settingsDir)
	if err != nil {
		return nil, err
	}
	if !tokExists || tokSize == 0 {
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}

	planEnv := a.accountEnv(acctHome, "")
	email, signedIn, err := a.runStatus(ctx, acctDir, planEnv)
	if err != nil {
		return nil, err
	}
	if !signedIn {
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}

	rt, err := a.runtimeForID(ctx, providerID)
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	rt.email = email
	rt.mu.Unlock()

	if discover {
		if err := rt.discoverModels(ctx, true); err != nil {
			if errors.Is(err, app.ErrOAuthExpired) {
				return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
			}
			return nil, err
		}
	}

	acct, restrictions, err := rt.accountInfo()
	if err != nil {
		return nil, err
	}
	models, err := rt.keptModels.Models(ctx)
	if err != nil {
		return nil, err
	}
	return &apppb.PluginAccountProbeResult{
		Account:      acct,
		Restrictions: restrictions,
		SignedOut:    false,
		Models:       models,
	}, nil
}

// AccountSignIn runs headless `agy login --no-browser` inside a fresh staging
// HOME, verifies isolation and default-account invariance, enforces email
// matching on re-login, and atomically moves the credential file into place.
func (a *Agent) AccountSignIn(
	ctx context.Context,
	providerID, expectedEmail string,
	challenge func(app.SignInChallenge) (string, error),
) (*apppb.PluginAccountSignInResult, error) {
	if !uri.ValidID(providerID) {
		return nil, errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return nil, errors.New("agy-acp: plugin directory not configured")
	}
	if challenge == nil {
		return nil, errors.New("agy-acp: sign-in challenge handler required")
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("agy-acp: agent is closed")
	}
	if a.signing[providerID] {
		a.mu.Unlock()
		return &apppb.PluginAccountSignInResult{Problem: errSignInBusy}, nil
	}
	a.signing[providerID] = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.signing, providerID)
		a.mu.Unlock()
	}()

	// Re-login guard: if a credential file already exists, refuse to overwrite
	// it without a known expected email.
	wantEmail := strings.TrimSpace(expectedEmail)
	targetExists, err := verifyRealDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if targetExists {
		targetSettings := filepath.Join(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
		tokExists, _, err := lstatTokenFile(targetSettings)
		if err != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
		if tokExists && wantEmail == "" {
			return &apppb.PluginAccountSignInResult{Problem: errSignInMissingEmail}, nil
		}
	}

	acctDir, err := ensureDirChain(a.dir, "accounts", providerID)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}

	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	stagingName := ".login-" + hex.EncodeToString(rnd[:])
	stagingDir, err := ensureDirChain(acctDir, stagingName)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	stagingSettings, err := ensureDirChain(stagingDir, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if _, err := ensureDirChain(stagingDir, "home", ".config"); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	stagingHome := filepath.Join(stagingDir, "home")

	// Login and status commands NEVER get macOS git/gh PATH wrappers.
	stagingEnv := a.accountEnv(stagingHome, "")
	defaultEnv := a.defaultStatusEnv()

	// Pre-check 1: record default login state before running login.
	defaultBeforeEmail, defaultBeforeSignedIn, err := a.runStatus(ctx, a.dir, defaultEnv)
	if err != nil {
		return signInProblem(ctx, err), nil
	}

	// Pre-check 2: fresh isolated HOME must not report signed in.
	_, isoSignedIn, err := a.runStatus(ctx, stagingDir, stagingEnv)
	if err != nil {
		return signInProblem(ctx, err), nil
	}
	if isoSignedIn {
		return &apppb.PluginAccountSignInResult{Problem: errSignInAlreadyIsolated}, nil
	}

	// Run headless `agy login --no-browser` in stagingDir.
	if problem := a.runSignInProcess(ctx, stagingDir, stagingEnv, challenge); problem != "" {
		return &apppb.PluginAccountSignInResult{Problem: problem}, nil
	}

	// Post-check 1: staging directory chain and regular credential file must exist.
	stagingOK, err := verifyRealDirChain(stagingDir, "home", ".gemini", "antigravity-cli")
	if err != nil || !stagingOK {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}
	tokExists, tokSize, err := lstatTokenFile(stagingSettings)
	if err != nil || !tokExists || tokSize == 0 {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}
	stagingToken := filepath.Join(stagingSettings, oauthTokenFile)
	if err := os.Chmod(stagingToken, 0o600); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}

	// Post-check 2: staging HOME must now report signed in.
	newEmail, stagingSignedIn, err := a.runStatus(ctx, stagingDir, stagingEnv)
	if err != nil {
		return signInProblem(ctx, err), nil
	}
	if !stagingSignedIn {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}

	// Post-check 3: default login must be unchanged.
	defaultAfterEmail, defaultAfterSignedIn, err := a.runStatus(ctx, a.dir, defaultEnv)
	if err != nil {
		return signInProblem(ctx, err), nil
	}
	if defaultAfterSignedIn != defaultBeforeSignedIn || !strings.EqualFold(defaultAfterEmail, defaultBeforeEmail) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInDefaultChanged}, nil
	}

	// Post-check 4: on re-login, email must match expectedEmail.
	if wantEmail != "" && (newEmail == "" || !strings.EqualFold(newEmail, wantEmail)) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInDifferentEmail}, nil
	}

	// Atomic commit: close any cached runtime for this account, verify the target
	// chain step by step, and rename the token file without reading its contents.
	a.dropRuntime(providerID)
	targetSettings, err := ensureDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if _, _, err := lstatTokenFile(targetSettings); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	targetToken := filepath.Join(targetSettings, oauthTokenFile)
	if err := os.Rename(stagingToken, targetToken); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	_ = os.RemoveAll(stagingDir)

	res, err := a.AccountProbe(ctx, providerID, true)
	if err != nil {
		if ctx.Err() != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}, nil
		}
		// Login already succeeded and committed; fall back to status-only probe
		// if model discovery hit a transient error.
		res, err = a.AccountProbe(ctx, providerID, false)
		if err != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
	}
	if res == nil || res.GetSignedOut() {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	return &apppb.PluginAccountSignInResult{
		SignedIn:     true,
		Account:      res.GetAccount(),
		Restrictions: res.GetRestrictions(),
		Models:       res.GetModels(),
	}, nil
}

// AccountDelete closes any runtime for providerID and removes its isolated
// directory without following symlinks or touching the default login.
func (a *Agent) AccountDelete(_ context.Context, providerID string) error {
	if !uri.ValidID(providerID) {
		return errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return errors.New("agy-acp: plugin directory not configured")
	}

	a.mu.Lock()
	if a.signing[providerID] {
		a.mu.Unlock()
		return errors.New(errSignInBusy)
	}
	rt := a.accounts[providerID]
	delete(a.accounts, providerID)
	a.mu.Unlock()

	if rt != nil {
		rt.close()
	}

	accountsDir := filepath.Join(a.dir, "accounts")
	fi, err := os.Lstat(accountsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errors.New("agy-acp: accounts path is not a real directory")
	}

	acctDir := filepath.Join(accountsDir, providerID)
	fi, err = os.Lstat(acctDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errors.New("agy-acp: account path is not a real directory")
	}
	return os.RemoveAll(acctDir)
}

func (a *Agent) dropRuntime(providerID string) {
	a.mu.Lock()
	rt := a.accounts[providerID]
	delete(a.accounts, providerID)
	a.mu.Unlock()
	if rt != nil {
		rt.close()
	}
}

func (a *Agent) defaultStatusEnv() []string {
	if a.cfg.Env != nil {
		return a.cfg.Env
	}
	return os.Environ()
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
	challenge func(app.SignInChallenge) (string, error),
) string {
	timeout := a.signInTimeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd, err := agentprocess.Command(a.cfg.Path, "login", "--no-browser")
	if err != nil {
		return errSignInFailed
	}
	cmd.Dir = stagingDir
	cmd.Env = stagingEnv
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errSignInFailed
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
		return errSignInFailed
	}
	stop := context.AfterFunc(lctx, tree.Kill)
	defer stop()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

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

	ctxProblem := func() string {
		if errors.Is(ctx.Err(), context.Canceled) {
			return errSignInCanceled
		}
		if errors.Is(lctx.Err(), context.DeadlineExceeded) {
			return errSignInTimeout
		}
		return errSignInFailed
	}

	var authURL string
	select {
	case ev := <-urlCh:
		if ev.problem != "" {
			finish(false)
			return ev.problem
		}
		authURL = ev.url
	case <-waitCh:
		finish(true)
		ev := <-urlCh
		if ev.problem != "" {
			return ev.problem
		}
		return ctxProblem()
	case <-lctx.Done():
		finish(false)
		return ctxProblem()
	}

	type codeEvent struct {
		code string
		err  error
	}
	codeCh := make(chan codeEvent, 1)
	go func() {
		deadline, _ := lctx.Deadline()
		c, cerr := challenge(app.SignInChallenge{URL: authURL, Expires: deadline})
		codeCh <- codeEvent{code: c, err: cerr}
	}()

	var rawCode string
	select {
	case ce := <-codeCh:
		if ce.err != nil {
			finish(false)
			if p := ctxProblem(); p != errSignInFailed {
				return p
			}
			return errSignInCanceled
		}
		rawCode = ce.code
	case <-waitCh:
		finish(true)
		return ctxProblem()
	case <-lctx.Done():
		finish(false)
		return ctxProblem()
	}

	code, ok := sanitizeSignInCode(rawCode)
	if !ok {
		finish(false)
		return errSignInInvalidCode
	}
	if _, err := io.WriteString(stdin, code+"\n"); err != nil {
		finish(false)
		return errSignInFailed
	}
	_ = stdin.Close()

	waitErr := <-waitCh
	finish(true)
	if !stop() {
		return ctxProblem()
	}
	if waitErr != nil {
		return errSignInFailed
	}
	return ""
}

// readSignInURL scans stdout up to maxSignInOutput bytes for the first URL
// line and validates it strictly as https://accounts.google.com/...
func readSignInURL(r io.Reader) (authURL, problem string) {
	br := bufio.NewReader(io.LimitReader(r, maxSignInOutput))
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if candidate := extractURLCandidate(trimmed); candidate != "" {
			if !validGoogleSignInURL(candidate) {
				return "", errSignInInvalidURL
			}
			return candidate, ""
		}
		if err != nil {
			return "", errSignInFailed
		}
	}
}

func extractURLCandidate(line string) string {
	for _, field := range strings.Fields(line) {
		lower := strings.ToLower(field)
		if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
			return field
		}
	}
	return ""
}

func validGoogleSignInURL(raw string) bool {
	if raw == "" || len(raw) > maxSignInURL {
		return false
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" &&
		strings.EqualFold(u.Hostname(), "accounts.google.com") &&
		u.Port() == "" &&
		u.User == nil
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

func (a *Agent) runStatus(ctx context.Context, dir string, env []string) (email string, signedIn bool, err error) {
	timeout := a.statusTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd, err := agentprocess.Command(a.cfg.Path, "login", "--status")
	if err != nil {
		return "", false, err
	}
	var out cappedBuffer
	out.max = maxStatusOutput
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	tree, err := agentprocess.StartTied(cmd)
	if err != nil {
		return "", false, err
	}
	defer tree.Kill()
	stop := context.AfterFunc(tctx, tree.Kill)
	waitErr := cmd.Wait()
	if !stop() {
		return "", false, tctx.Err()
	}
	if out.over {
		return "", false, errors.New("agy-acp: status output exceeded bound")
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return "", false, nil
		}
		return "", false, waitErr
	}
	email, signedIn = parseStatusOutput(out.buf.Bytes())
	return email, signedIn, nil
}

type cappedBuffer struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.max {
		c.over = true
		return 0, errors.New("output exceeded bound")
	}
	return c.buf.Write(p)
}

func (a *Agent) prepareAccountHome(id string, withDarwinWrappers bool) (acctDir, acctHome, settingsDir, wrapperBin string, err error) {
	acctDir, err = ensureDirChain(a.dir, "accounts", id)
	if err != nil {
		return "", "", "", "", err
	}
	settingsDir, err = ensureDirChain(acctDir, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return "", "", "", "", err
	}
	configDir, err := ensureDirChain(acctDir, "home", ".config")
	if err != nil {
		return "", "", "", "", err
	}
	acctHome = filepath.Join(acctDir, "home")

	if err := syncSymlinkList(a.realHome, acctHome, homeSymlinks); err != nil {
		return "", "", "", "", err
	}
	realConfig := filepath.Join(a.realHome, ".config")
	if err := syncSymlinkList(realConfig, configDir, configSymlinks); err != nil {
		return "", "", "", "", err
	}

	if withDarwinWrappers {
		wrapperBin, err = a.prepareDarwinWrappers(acctDir)
		if err != nil {
			return "", "", "", "", err
		}
	}
	return acctDir, acctHome, settingsDir, wrapperBin, nil
}

func ensureRealDir(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.Mkdir(path, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mkErr
		}
		fi, err = os.Lstat(path)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errors.New("agy-acp: account path is not a real directory")
	}
	return nil
}

func ensureDirChain(base string, parts ...string) (string, error) {
	cur := base
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		if err := ensureRealDir(cur); err != nil {
			return "", err
		}
	}
	return cur, nil
}

func verifyRealDirChain(base string, parts ...string) (bool, error) {
	cur := base
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false, errors.New("agy-acp: account path is not a real directory")
		}
	}
	return true, nil
}

func lstatTokenFile(settingsDir string) (exists bool, size int64, err error) {
	fi, err := os.Lstat(filepath.Join(settingsDir, oauthTokenFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return false, 0, errors.New("agy-acp: credential path is not a regular file")
	}
	return true, fi.Size(), nil
}

func syncSymlinkList(srcDir, dstDir string, names []string) error {
	for _, name := range names {
		src := filepath.Join(srcDir, name)
		dst := filepath.Join(dstDir, name)
		_, srcErr := os.Lstat(src)
		srcExists := srcErr == nil
		if srcErr != nil && !errors.Is(srcErr, os.ErrNotExist) {
			continue
		}
		fi, dstErr := os.Lstat(dst)
		if !srcExists {
			if dstErr == nil && fi.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(dst)
			}
			continue
		}
		if errors.Is(dstErr, os.ErrNotExist) {
			if err := os.Symlink(src, dst); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			continue
		}
		if dstErr != nil {
			return dstErr
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			// Real file or directory created inside the isolated home: leave untouched.
			continue
		}
		target, err := os.Readlink(dst)
		if err != nil || target != src {
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Symlink(src, dst); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
	}
	return nil
}

func (a *Agent) accountEnv(acctHome, wrapperBin string) []string {
	type entry struct {
		key, val string
	}
	var entries []entry
	idx := map[string]int{}
	set := func(k, v string) {
		if i, ok := idx[k]; ok {
			entries[i].val = v
			return
		}
		idx[k] = len(entries)
		entries = append(entries, entry{key: k, val: v})
	}
	isStripped := func(k string) bool {
		switch k {
		case "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_GENAI_USE_VERTEXAI":
			return true
		}
		if a.wrapOS == "linux" {
			if k == "GNOME_KEYRING_CONTROL" || k == "GNOME_KEYRING_PID" || strings.HasPrefix(k, "KWALLET_") {
				return true
			}
		}
		return false
	}
	for _, kv := range a.baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || isStripped(k) {
			continue
		}
		set(k, v)
	}

	set("HOME", acctHome)
	if a.wrapOS == "linux" {
		// Short non-connectable address avoids Linux sun_path limits and blocks
		// Secret Service fallback to $XDG_RUNTIME_DIR/bus or autolaunch.
		set("DBUS_SESSION_BUS_ADDRESS", "unix:path=/dev/null")
	}

	setIfUnsetAndExists := func(key, target string) {
		if i, ok := idx[key]; ok && entries[i].val != "" {
			return
		}
		if _, err := os.Stat(target); err == nil {
			set(key, target)
		}
	}
	setIfUnsetAndExists("GIT_CONFIG_GLOBAL", filepath.Join(a.realHome, ".gitconfig"))
	setIfUnsetAndExists("NPM_CONFIG_USERCONFIG", filepath.Join(a.realHome, ".npmrc"))
	setIfUnsetAndExists("NPM_CONFIG_CACHE", filepath.Join(a.realHome, ".npm"))
	setIfUnsetAndExists("GOPATH", filepath.Join(a.realHome, "go"))
	setIfUnsetAndExists("GOMODCACHE", filepath.Join(a.realHome, "go", "pkg", "mod"))
	setIfUnsetAndExists("CARGO_HOME", filepath.Join(a.realHome, ".cargo"))
	setIfUnsetAndExists("RUSTUP_HOME", filepath.Join(a.realHome, ".rustup"))
	if a.wrapOS == "darwin" {
		setIfUnsetAndExists("GOCACHE", filepath.Join(a.realHome, "Library", "Caches", "go-build"))
		setIfUnsetAndExists("PIP_CACHE_DIR", filepath.Join(a.realHome, "Library", "Caches", "pip"))
		setIfUnsetAndExists("UV_CACHE_DIR", filepath.Join(a.realHome, "Library", "Caches", "uv"))
	} else {
		setIfUnsetAndExists("GOCACHE", filepath.Join(a.realHome, ".cache", "go-build"))
		setIfUnsetAndExists("PIP_CACHE_DIR", filepath.Join(a.realHome, ".cache", "pip"))
		setIfUnsetAndExists("UV_CACHE_DIR", filepath.Join(a.realHome, ".cache", "uv"))
	}

	if wrapperBin != "" {
		curPath := ""
		if i, ok := idx["PATH"]; ok {
			curPath = entries[i].val
		}
		if curPath != "" {
			set("PATH", wrapperBin+string(os.PathListSeparator)+curPath)
		} else {
			set("PATH", wrapperBin)
		}
	}

	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.key + "=" + e.val
	}
	return out
}

func (a *Agent) prepareDarwinWrappers(acctDir string) (string, error) {
	binDir, err := ensureRealDirPath(acctDir, "bin")
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(a.realHome, "\x00\n\r") {
		return "", errors.New("agy-acp: invalid home path")
	}
	accountsPrefix := filepath.Clean(filepath.Join(a.dir, "accounts"))
	pathEnv := envValue(a.baseEnv, "PATH")
	for _, tool := range []string{"git", "gh"} {
		wrapperPath := filepath.Join(binDir, tool)
		if fi, err := os.Lstat(wrapperPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(wrapperPath)
		}
		realBin := lookPathExcluding(tool, pathEnv, accountsPrefix)
		if realBin == "" || strings.ContainsAny(realBin, "\x00\n\r") {
			_ = os.Remove(wrapperPath)
			continue
		}
		script := fmt.Sprintf("#!/bin/sh\nHOME=%s exec %s \"$@\"\n", shellQuote(a.realHome), shellQuote(realBin))
		if err := writeExecutableFile(wrapperPath, []byte(script)); err != nil {
			return "", err
		}
	}
	return binDir, nil
}

func ensureRealDirPath(base, name string) (string, error) {
	p := filepath.Join(base, name)
	if err := ensureRealDir(p); err != nil {
		return "", err
	}
	return p, nil
}

func writeExecutableFile(path string, content []byte) error {
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, content, 0o700); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func lookPathExcluding(name, pathEnv, excludePrefix string) string {
	resolvedExclude := excludePrefix
	if r, err := filepath.EvalSymlinks(excludePrefix); err == nil {
		resolvedExclude = filepath.Clean(r)
	}
	inExcluded := func(dir string) bool {
		clean := filepath.Clean(dir)
		if clean == excludePrefix || strings.HasPrefix(clean, excludePrefix+string(os.PathSeparator)) {
			return true
		}
		if r, err := filepath.EvalSymlinks(clean); err == nil {
			rc := filepath.Clean(r)
			if rc == resolvedExclude || strings.HasPrefix(rc, resolvedExclude+string(os.PathSeparator)) {
				return true
			}
		}
		return false
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" || inExcluded(dir) {
			continue
		}
		cand := filepath.Join(dir, name)
		fi, err := os.Stat(cand)
		if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		return abs
	}
	return ""
}
