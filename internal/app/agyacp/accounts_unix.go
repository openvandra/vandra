//go:build linux || darwin

package agyacp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	maxStatusOutput = 32 << 10

	// Allowlisted fixed error strings for structured sign-in. Raw agy output,
	// URLs, authorization codes, and credential paths are never included.
	errSignInCanceled        = "sign-in canceled"
	errSignInTimeout         = "sign-in timed out"
	errSignInFailed          = "sign-in failed"
	errSignInRollbackFailed  = "sign-in failed and restoring the previous login failed; sign in again or recreate this account"
	errSignInInvalidURL      = "invalid sign-in URL"
	errSignInAlreadyIsolated = "isolated home is already signed in"
	errSignInNoCredFile      = "sign-in did not write an isolated credential file"
	errSignInDefaultChanged  = "default sign-in changed during login; aborted to avoid overwriting it"
	errSignInDifferentEmail  = "signed in with a different email; keeping the existing login"
	errSignInMissingEmail    = "re-login requires a known email; delete and recreate this account"
	errSignInInvalidCode     = "invalid authorization code"
)

var xdgVars = []string{
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_CACHE_HOME",
	"XDG_STATE_HOME",
}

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
	return a.runtimeForID(ctx, id, false)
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
	if a.deleting[id] || a.signing[id] != nil {
		a.mu.Unlock()
		return nil, errAccountBusy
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
	return a.runtimeForID(ctx, id, false)
}

// Status can refresh credentials too. Share the initialization barrier so
// neither re-login nor deletion can move files out from under that process.
func (a *Agent) beginAccountRead(ctx context.Context, id string, verifying bool) (func(), error) {
	if !uri.ValidID(id) {
		return nil, errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return nil, errors.New("agy-acp: plugin directory not configured")
	}
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return nil, errors.New("agy-acp: agent is closed")
		}
		if a.deleting[id] || (!verifying && a.signing[id] != nil) {
			a.mu.Unlock()
			return nil, errAccountBusy
		}
		if wait := a.initWait[id]; wait != nil {
			a.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		a.initWait[id] = done
		a.mu.Unlock()
		return func() {
			a.mu.Lock()
			delete(a.initWait, id)
			close(done)
			a.mu.Unlock()
		}, nil
	}
}

func (a *Agent) runtimeForID(ctx context.Context, id string, verifying bool) (*accountRuntime, error) {
	end, err := a.beginAccountRead(ctx, id, verifying)
	if err != nil {
		return nil, err
	}
	defer end()
	a.mu.Lock()
	rt := a.accounts[id]
	a.mu.Unlock()
	if _, err := a.prepareAccountTokens(id, verifying); err != nil {
		return nil, err
	}
	if rt != nil {
		return rt, nil
	}
	if hook := a.onBeforeInit; hook != nil {
		hook(id)
	}
	acctDir, acctHome, settingsDir, wrapperBin, err := a.prepareAccountHome(id, a.wrapOS == "darwin")
	if err != nil {
		return nil, err
	}
	rt, err = a.newRuntime(
		context.Background(), id, acctDir, acctHome, settingsDir,
		a.accountEnv(acctHome, wrapperBin), a.accountEnv(acctHome, ""),
		filepath.Join(acctDir, accountKeptFile), a.holdKey(id), true,
	)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closed || a.deleting[id] {
		closed := a.closed
		a.mu.Unlock()
		rt.close()
		if closed {
			return nil, errors.New("agy-acp: agent is closed")
		}
		return nil, errAccountBusy
	}
	a.accounts[id] = rt
	a.mu.Unlock()
	return rt, nil
}

func (a *Agent) accountStatus(ctx context.Context, id string, verifying bool) (string, bool, error) {
	if !verifying && a.onBeforeProbeRead != nil {
		a.onBeforeProbeRead(id)
	}
	end, err := a.beginAccountRead(ctx, id, verifying)
	if err != nil {
		return "", false, err
	}
	defer end()
	if ok, err := a.prepareAccountTokens(id, verifying); err != nil || !ok {
		return "", false, err
	}
	dir := filepath.Join(a.dir, "accounts", id)
	return a.runStatus(ctx, dir, a.accountEnv(filepath.Join(dir, "home"), ""))
}

// AccountProbe checks whether the isolated account is signed in, updates its
// email, and when discover is true learns its tier and model catalog.
func (a *Agent) AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	return a.accountProbe(ctx, providerID, discover, false)
}

func (a *Agent) accountProbe(ctx context.Context, providerID string, discover, allowDuringSignIn bool) (*apppb.PluginAccountProbeResult, error) {
	clearCachedEmail := func() {
		a.mu.Lock()
		rt := a.accounts[providerID]
		a.mu.Unlock()
		if rt != nil {
			rt.mu.Lock()
			rt.email = ""
			rt.tier = Tier{}
			rt.mu.Unlock()
		}
	}

	email, signedIn, err := a.accountStatus(ctx, providerID, allowDuringSignIn)
	if err != nil {
		return nil, err
	}
	if !signedIn {
		clearCachedEmail()
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}

	rt, err := a.runtimeForID(ctx, providerID, allowDuringSignIn)
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	rt.email = email
	rt.mu.Unlock()

	if discover {
		if err := rt.discoverModels(ctx, true); err != nil {
			if errors.Is(err, app.ErrOAuthExpired) {
				clearCachedEmail()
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
// matching on re-login, and verifies the installed login before committing.
func (a *Agent) AccountSignIn(
	ctx context.Context,
	providerID, expectedEmail string,
	challenge func(context.Context, app.SignInChallenge) (string, error),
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

	var signCtx context.Context
	var signCancel context.CancelFunc
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return nil, errors.New("agy-acp: agent is closed")
		}
		if a.signing[providerID] != nil || a.deleting[providerID] {
			a.mu.Unlock()
			return nil, errAccountBusy
		}
		if waitCh := a.initWait[providerID]; waitCh != nil {
			a.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if rt := a.accounts[providerID]; rt != nil && rt.acp.Busy() {
			a.mu.Unlock()
			return nil, errAccountBusy
		}
		signCtx, signCancel = context.WithCancel(ctx)
		a.signing[providerID] = signCancel
		a.signInWG.Add(1)
		a.mu.Unlock()
		break
	}
	defer func() {
		signCancel()
		a.mu.Lock()
		delete(a.signing, providerID)
		a.mu.Unlock()
		a.signInWG.Done()
	}()

	// Refuse sign-in if an earlier Node left an unclaimed running turn on this account.
	if acpagent.HasHeldTurn(signCtx, a.cfg.Holds, a.holdKey(providerID), providerID) {
		return nil, errAccountBusy
	}

	// Re-login guard: recover any leftover backup from an interrupted re-login,
	// then refuse to overwrite an existing credential file without expectedEmail.
	if err := a.recoverAccountToken(providerID); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	wantEmail := strings.TrimSpace(expectedEmail)
	targetExists, err := verifyRealDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if targetExists {
		targetSettings := filepath.Join(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
		existing, err := tokenFiles(targetSettings)
		if err != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
		if len(existing) > 0 && wantEmail == "" {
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
	defaultBeforeEmail, defaultBeforeSignedIn, err := a.runStatus(signCtx, a.dir, defaultEnv)
	if err != nil {
		return signInProblem(signCtx, err), nil
	}

	// Pre-check 2: fresh isolated HOME must not report signed in.
	_, isoSignedIn, err := a.runStatus(signCtx, stagingDir, stagingEnv)
	if err != nil {
		return signInProblem(signCtx, err), nil
	}
	if isoSignedIn {
		return &apppb.PluginAccountSignInResult{Problem: errSignInAlreadyIsolated}, nil
	}

	// Run headless `agy login --no-browser` in stagingDir.
	if failure := a.runSignInProcess(signCtx, stagingDir, stagingEnv, challenge); failure != nil {
		return failure, nil
	}

	// Post-check 1: staging directory chain and regular credential file must exist.
	stagingReady := func() bool {
		if ok, err := verifyRealDirChain(stagingDir, "home", ".gemini", "antigravity-cli"); err != nil || !ok {
			return false
		}
		ok, err := prepareTokens(stagingSettings)
		return err == nil && ok
	}
	if !stagingReady() {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}

	// Post-check 2: staging HOME must now report signed in.
	newEmail, stagingSignedIn, err := a.runStatus(signCtx, stagingDir, stagingEnv)
	if err != nil {
		return signInProblem(signCtx, err), nil
	}
	if !stagingSignedIn {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}

	// Post-check 3: default login must be unchanged.
	defaultAfterEmail, defaultAfterSignedIn, err := a.runStatus(signCtx, a.dir, defaultEnv)
	if err != nil {
		return signInProblem(signCtx, err), nil
	}
	if defaultAfterSignedIn != defaultBeforeSignedIn || !strings.EqualFold(defaultAfterEmail, defaultBeforeEmail) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInDefaultChanged}, nil
	}

	// Post-check 4: on re-login, email must match expectedEmail.
	if wantEmail != "" && (newEmail == "" || !strings.EqualFold(newEmail, wantEmail)) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInDifferentEmail}, nil
	}

	// Post-check 5 (BEFORE swapping): probe tier, restrictions, and models
	// inside the staging HOME so any discovery failure or cancellation leaves
	// the existing login completely untouched.
	if !stagingReady() {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}
	stagedAcct, stagedRestrictions, stagedModels, stageProblem := a.probeStaging(signCtx, stagingDir, stagingHome, stagingSettings, stagingEnv, newEmail)
	if stageProblem != "" {
		return &apppb.PluginAccountSignInResult{Problem: stageProblem}, nil
	}

	// Re-check busy/closed right before committing.
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}, nil
	}
	if a.deleting[providerID] {
		a.mu.Unlock()
		return nil, errAccountBusy
	}
	if rt := a.accounts[providerID]; rt != nil && rt.acp.Busy() {
		a.mu.Unlock()
		return nil, errAccountBusy
	}
	a.mu.Unlock()
	if acpagent.HasHeldTurn(signCtx, a.cfg.Holds, a.holdKey(providerID), providerID) {
		return nil, errAccountBusy
	}

	postRes, problem := a.installLogin(signCtx, providerID, acctDir, stagingName, newEmail)
	if problem != "" {
		return &apppb.PluginAccountSignInResult{Problem: problem}, nil
	}

	acct := stagedAcct
	if acct == nil {
		acct = postRes.GetAccount()
	} else if acct.GetEmail() == "" && postRes.GetAccount().GetEmail() != "" {
		acct = &apppb.AgentAccount{Label: acct.GetLabel(), Email: postRes.GetAccount().GetEmail()}
	}
	restrictions := stagedRestrictions
	if restrictions == nil {
		restrictions = postRes.GetRestrictions()
	}
	models := stagedModels
	if len(models) == 0 {
		models = postRes.GetModels()
	}
	return &apppb.PluginAccountSignInResult{
		SignedIn:     true,
		Account:      acct,
		Restrictions: restrictions,
		Models:       models,
	}, nil
}

// probeStaging starts a short-lived runtime against stagingHome (never
// touching acctHome or shared holds) to discover tier, restrictions, and
// models before committing the new token.
func (a *Agent) probeStaging(
	ctx context.Context,
	stagingDir, stagingHome, stagingSettings string,
	stagingEnv []string,
	email string,
) (*apppb.AgentAccount, *apppb.AgentRestrictions, []*apppb.Model, string) {
	rt, err := a.newRuntime(
		context.Background(),
		"staging",
		stagingDir,
		stagingHome,
		stagingSettings,
		stagingEnv,
		stagingEnv,
		filepath.Join(stagingDir, accountKeptFile),
		"",
		false,
	)
	if err != nil {
		return nil, nil, nil, errSignInFailed
	}
	defer rt.close()
	rt.mu.Lock()
	rt.email = email
	rt.mu.Unlock()

	if err := rt.discoverModels(ctx, true); err != nil {
		if ctx.Err() != nil {
			return nil, nil, nil, errSignInCanceled
		}
		if errors.Is(err, app.ErrOAuthExpired) {
			return nil, nil, nil, errSignInFailed
		}
		// Transient model-discovery error: keep status-confirmed sign-in with
		// whatever account info is available.
	}
	acct, restrictions, err := rt.accountInfo()
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, nil, errSignInCanceled
		}
		return nil, nil, nil, errSignInFailed
	}
	models, err := rt.keptModels.Models(ctx)
	if err != nil && ctx.Err() != nil {
		return nil, nil, nil, errSignInCanceled
	}
	return acct, restrictions, models, ""
}

func (a *Agent) recoverAllAccountTokens() {
	if a.dir == "" {
		return
	}
	if ok, err := verifyRealDirChain(a.dir, "accounts"); err != nil || !ok {
		return
	}
	accountsDir := filepath.Join(a.dir, "accounts")
	entries, err := os.ReadDir(accountsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !uri.ValidID(entry.Name()) {
			continue
		}
		_ = a.recoverAccountToken(entry.Name())
	}
}

func (a *Agent) recoverAccountToken(providerID string) error {
	if a.dir == "" || !uri.ValidID(providerID) {
		return nil
	}
	exists, err := verifyRealDirChain(a.dir, "accounts", providerID)
	if err != nil || !exists {
		return err
	}
	accountDir := filepath.Join(a.dir, "accounts", providerID)
	if err := removeAbandonedLogins(accountDir); err != nil {
		return err
	}
	exists, err = verifyRealDirChain(accountDir, "home", ".gemini", "antigravity-cli")
	if err != nil || !exists {
		return err
	}
	dir := filepath.Join(accountDir, "home", ".gemini", "antigravity-cli")
	if err := restoreTokens(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.RemoveAll(discardedTokens)
}

// A crash before installation can leave credentials in a staging HOME.
// Only startup and the exclusive sign-in path know no login is using it.
func removeAbandonedLogins(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	for {
		entries, err := f.ReadDir(16)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			suffix, ok := strings.CutPrefix(entry.Name(), ".login-")
			if !ok || !entry.IsDir() || len(suffix) != 32 {
				continue
			}
			if _, err := hex.DecodeString(suffix); err != nil {
				continue
			}
			if err := root.RemoveAll(entry.Name()); err != nil {
				return err
			}
		}
	}
}

// AccountDelete closes any idle runtime for providerID and removes its isolated
// directory via os.Root without following symlinks or touching the default login.
// Returns errAccountBusy if a sign-in or turn (including an unclaimed held turn)
// is active on providerID.
func (a *Agent) AccountDelete(ctx context.Context, providerID string) error {
	if !uri.ValidID(providerID) {
		return errors.New("agy-acp: invalid account id")
	}
	if a.dir == "" {
		return errors.New("agy-acp: plugin directory not configured")
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("agy-acp: agent is closed")
	}
	if a.signing[providerID] != nil || a.deleting[providerID] {
		a.mu.Unlock()
		return errAccountBusy
	}
	a.deleting[providerID] = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.deleting, providerID)
		a.mu.Unlock()
	}()

	// Wait for any in-flight initialization of this account to finish before checking/removing.
	for {
		a.mu.Lock()
		waitCh := a.initWait[providerID]
		a.mu.Unlock()
		if waitCh == nil {
			break
		}
		select {
		case <-waitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	a.mu.Lock()
	if rt := a.accounts[providerID]; rt != nil && rt.acp.Busy() {
		a.mu.Unlock()
		return errAccountBusy
	}
	a.mu.Unlock()

	if acpagent.HasHeldTurn(ctx, a.cfg.Holds, a.holdKey(providerID), providerID) {
		return errAccountBusy
	}

	a.mu.Lock()
	rt := a.accounts[providerID]
	if rt != nil && rt.acp.Busy() {
		a.mu.Unlock()
		return errAccountBusy
	}
	delete(a.accounts, providerID)
	a.mu.Unlock()

	if rt != nil {
		rt.close()
	}

	if hook := a.onBeforeDeleteRemove; hook != nil {
		hook(providerID)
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

	root, err := os.OpenRoot(accountsDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.RemoveAll(providerID)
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
	// Drain extra diagnostics so a full pipe cannot interrupt sign-in.
	if c.over || c.buf.Len()+len(p) > c.max {
		c.over = true
		return len(p), nil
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
		case "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_GENAI_USE_VERTEXAI",
			"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME":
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
	// A private HOME on macOS has no default keychain. Use the same
	// backend for login and every later read or renewal.
	set("AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "1")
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
	var xdgBlock strings.Builder
	for _, key := range xdgVars {
		val, ok := envLookup(a.baseEnv, key)
		if ok && !strings.ContainsAny(val, "\x00\n\r") {
			fmt.Fprintf(&xdgBlock, "export %s=%s\n", key, shellQuote(val))
		} else {
			fmt.Fprintf(&xdgBlock, "unset %s\n", key)
		}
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
		script := fmt.Sprintf("#!/bin/sh\nexport HOME=%s\n%sexec %s \"$@\"\n", shellQuote(a.realHome), xdgBlock.String(), shellQuote(realBin))
		if err := writeExecutableFile(binDir, tool, wrapperPath, []byte(script)); err != nil {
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

func writeExecutableFile(dir, tool, path string, content []byte) error {
	f, err := os.CreateTemp(dir, "."+tool+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o700); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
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
		if resolved, err := filepath.EvalSymlinks(cand); err == nil {
			if inExcluded(filepath.Dir(resolved)) {
				continue
			}
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		return abs
	}
	return ""
}
