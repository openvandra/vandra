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
	"syscall"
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
	id, err := accountIDOf(p)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return a.PlanLimits(ctx, afterTurn)
	}
	rt, lock, done, err := a.enterRuntime(ctx, id, true, (*accountRuntime).beginIdleHold)
	if err != nil {
		return nil, err
	}
	defer releaseAccount(lock)
	defer done()
	if hook := a.onBeforePlanRead; hook != nil {
		hook(rt.id)
	}
	return rt.plan.PlanLimits(ctx, afterTurn, lock)
}

// The caller holds the shared lock through the operation, including when
// the runtime was cached. Reattachment must not recreate a deleted account.
func (a *Agent) runtimeFor(ctx context.Context, id string, create bool) (*accountRuntime, *os.File, error) {
	rt, lock, _, err := a.enterRuntime(ctx, id, create, nil)
	return rt, lock, err
}

func (a *Agent) enterRuntime(ctx context.Context, id string, create bool, enter func(*accountRuntime) func()) (*accountRuntime, *os.File, func(), error) {
	if id == "" {
		return a.defaultRT, nil, func() {}, nil
	}
	lock, _, err := a.beginAccountRead(ctx, id, create)
	if err != nil {
		return nil, nil, nil, err
	}
	if lock == nil {
		return nil, nil, nil, app.ErrNoTurn
	}
	rt, done, err := a.runtimeLocked(ctx, id, enter)
	if err != nil {
		releaseAccount(lock)
		return nil, nil, nil, err
	}
	if done == nil {
		done = func() {}
	}
	return rt, lock, done, nil
}

// Status can refresh credentials too. A probe must lock even when no
// credential is visible yet, since a login may be between renames.
func (a *Agent) beginAccountRead(ctx context.Context, id string, create bool) (*os.File, bool, error) {
	if !uri.ValidID(id) || a.dir == "" {
		return nil, false, errors.New("agy-acp: invalid account directory")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, false, errors.New("agy-acp: agent is closed")
	}
	if a.deleting[id] || a.signing[id] != nil {
		a.mu.Unlock()
		return nil, false, errAccountBusy
	}
	// Finish creating the directory before deletion can try to lock it.
	var err error
	exists := true
	if create {
		_, err = ensureDirChain(a.dir, "accounts", id)
	} else {
		exists, err = verifyRealDirChain(a.dir, "accounts", id)
	}
	a.mu.Unlock()
	if err != nil || !exists {
		return nil, false, err
	}
	dir := filepath.Join(a.dir, "accounts", id)
	lock, err := lockAccountRead(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	ready, err := prepareTokens(filepath.Join(dir, "home", ".gemini", "antigravity-cli"))
	if err != nil {
		_ = lock.Close()
		return nil, false, err
	}
	return lock, ready, nil
}

func (a *Agent) runtimeLocked(ctx context.Context, id string, enter func(*accountRuntime) func()) (*accountRuntime, func(), error) {
	// Shared directory locks let probes and turns overlap. Only the first
	// construction of this account's runtime needs an in-process barrier.
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return nil, nil, errors.New("agy-acp: agent is closed")
		}
		if rt := a.accounts[id]; rt != nil {
			var release func()
			if enter != nil {
				release = enter(rt)
			}
			a.mu.Unlock()
			return rt, release, nil
		}
		if done := a.initWait[id]; done != nil {
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-done:
				continue
			}
		}
		done := make(chan struct{})
		a.initWait[id] = done
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.initWait, id)
			close(done)
			a.mu.Unlock()
		}()
		break
	}
	if hook := a.onBeforeInit; hook != nil {
		hook(id)
	}
	acctDir, acctHome, settingsDir, wrapperBin, err := a.prepareAccountHome(id, a.wrapOS == "darwin")
	if err != nil {
		return nil, nil, err
	}
	rt, err := a.newRuntime(
		context.Background(), id, acctDir, acctHome, settingsDir,
		a.accountEnv(acctHome, wrapperBin), a.accountEnv(acctHome, ""),
		filepath.Join(acctDir, accountKeptFile), a.holdKey(id), true,
	)
	if err != nil {
		return nil, nil, err
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		rt.close()
		return nil, nil, errors.New("agy-acp: agent is closed")
	}
	a.accounts[id] = rt
	var release func()
	if enter != nil {
		release = enter(rt)
	}
	a.mu.Unlock()
	return rt, release, nil
}

func (a *Agent) signedOut(id string) *apppb.PluginAccountProbeResult {
	a.mu.Lock()
	rt := a.accounts[id]
	a.mu.Unlock()
	if rt != nil {
		rt.mu.Lock()
		rt.email = ""
		rt.tier = Tier{}
		rt.mu.Unlock()
	}
	return &apppb.PluginAccountProbeResult{SignedOut: true}
}

// AccountProbe checks whether the isolated account is signed in, updates its
// email, and when discover is true learns its tier and model catalog.
func (a *Agent) AccountProbe(ctx context.Context, id string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	lock, ready, err := a.beginAccountRead(ctx, id, false)
	if err != nil {
		return nil, err
	}
	defer releaseAccount(lock)
	if !ready {
		return a.signedOut(id), nil
	}
	return a.probeLocked(ctx, id, lock, discover)
}

func (a *Agent) probeLocked(ctx context.Context, id string, lock *os.File, discover bool) (*apppb.PluginAccountProbeResult, error) {
	dir := lock.Name()
	email, signedIn, err := a.runStatus(ctx, dir, a.accountEnv(filepath.Join(dir, "home"), ""), lock)
	if err != nil {
		return nil, err
	}
	if !signedIn {
		return a.signedOut(id), nil
	}
	rt, _, err := a.runtimeLocked(ctx, id, nil)
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	rt.email = email
	rt.mu.Unlock()

	if discover {
		hadProc := rt.acp.Running()
		err := rt.discoverModels(ctx)
		if !hadProc {
			// A cold discovery probe should not leave a fresh agy acp process
			// resident for idleAfter when refreshing many accounts in sequence.
			rt.stopIfIdle()
		}
		if err != nil {
			if errors.Is(err, app.ErrOAuthExpired) {
				return a.signedOut(id), nil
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

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("agy-acp: agent is closed")
	}
	if a.signing[providerID] != nil || a.deleting[providerID] {
		a.mu.Unlock()
		return nil, errAccountBusy
	}
	signCtx, signCancel := context.WithCancel(ctx)
	a.signing[providerID] = signCancel
	a.signInWG.Add(1)
	a.mu.Unlock()
	defer func() {
		signCancel()
		a.mu.Lock()
		delete(a.signing, providerID)
		rt := a.accounts[providerID]
		a.mu.Unlock()
		if rt != nil {
			rt.scheduleIdleReap()
		}
		a.signInWG.Done()
	}()

	if signCtx.Err() != nil {
		return signInProblem(signCtx, nil), nil
	}
	acctDir, err := ensureDirChain(a.dir, "accounts", providerID)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	// Keep staging, verification, rollback and deferred cleanup under one lock.
	lock, err := tryAccountLock(acctDir, syscall.LOCK_EX)
	if errors.Is(err, errAccountBusy) {
		return nil, err
	}
	if err != nil {
		return signInProblem(signCtx, err), nil
	}
	defer releaseAccount(lock)
	if a.accountInUse(signCtx, providerID) {
		return nil, errAccountBusy
	}

	settings, err := recoverLogin(lock)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	wantEmail := strings.TrimSpace(expectedEmail)
	if settings != "" {
		existing, err := tokenFiles(settings)
		if err != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
		if hasToken(existing) && wantEmail == "" {
			return &apppb.PluginAccountSignInResult{Problem: errSignInMissingEmail}, nil
		}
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
	_, isoSignedIn, err := a.runStatus(signCtx, stagingDir, stagingEnv, lock)
	if err != nil {
		return signInProblem(signCtx, err), nil
	}
	if isoSignedIn {
		return &apppb.PluginAccountSignInResult{Problem: errSignInAlreadyIsolated}, nil
	}

	// Run headless `agy login --no-browser` in stagingDir.
	if failure := a.runSignInProcess(signCtx, stagingDir, stagingEnv, challenge, lock); failure != nil {
		return failure, nil
	}

	// Post-check 1: staging directory chain and regular credential file must exist.
	if !loginReady(stagingDir) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}

	// Post-check 2: staging HOME must now report signed in.
	newEmail, stagingSignedIn, err := a.runStatus(signCtx, stagingDir, stagingEnv, lock)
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
	if !loginReady(stagingDir) {
		return &apppb.PluginAccountSignInResult{Problem: errSignInNoCredFile}, nil
	}
	stagedAcct, stagedRestrictions, stagedModels, stageProblem := a.probeStaging(signCtx, lock, stagingDir, stagingHome, stagingSettings, stagingEnv, newEmail)
	if stageProblem != "" {
		return &apppb.PluginAccountSignInResult{Problem: stageProblem}, nil
	}

	// Re-check busy/closed right before committing.
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}, nil
	}
	a.mu.Unlock()
	if a.accountInUse(signCtx, providerID) {
		return nil, errAccountBusy
	}

	postRes, problem := a.installLogin(signCtx, providerID, lock, stagingName, newEmail)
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
	lock *os.File,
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
		lock,
	)
	if err != nil {
		return nil, nil, nil, errSignInFailed
	}
	defer rt.close()
	rt.mu.Lock()
	rt.email = email
	rt.mu.Unlock()

	if err := rt.discoverModels(ctx); err != nil {
		if ctx.Err() != nil || errors.Is(err, app.ErrOAuthExpired) {
			return nil, nil, nil, signInProblem(ctx, err).GetProblem()
		}
		// Transient model-discovery error: keep status-confirmed sign-in with
		// whatever account info is available.
	}
	acct, restrictions, err := rt.accountInfo()
	if err != nil {
		return nil, nil, nil, signInProblem(ctx, err).GetProblem()
	}
	models, err := rt.keptModels.Models(ctx)
	if err != nil && ctx.Err() != nil {
		return nil, nil, nil, signInProblem(ctx, err).GetProblem()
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
		dir := filepath.Join(accountsDir, entry.Name())
		// A busy account belongs to a live generation. Its next reader
		// will retry recovery if that generation exits unexpectedly.
		lock, err := tryAccountLock(dir, syscall.LOCK_EX)
		if err == nil {
			_, _ = recoverLogin(lock)
			_ = lock.Close()
		}
	}
}

var errRecoveryNeeded = errors.New("agy-acp: interrupted account login")

func checkAccountRead(lock *os.File) error {
	if err := visitStaging(lock, func(string) error { return errRecoveryNeeded }); err != nil {
		return err
	}
	settings, err := accountSettings(lock.Name())
	if err != nil || settings == "" {
		return err
	}
	for _, name := range []string{movingTokens, previousTokens, discardedTokens, oauthTokenBackupFile} {
		if _, err := os.Lstat(filepath.Join(settings, name)); err == nil {
			return errRecoveryNeeded
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func recoverLogin(lock *os.File) (string, error) {
	if err := visitStaging(lock, os.RemoveAll); err != nil {
		return "", err
	}
	settings, err := accountSettings(lock.Name())
	if err != nil || settings == "" {
		return "", err
	}
	return settings, restoreTokens(settings)
}

func accountSettings(dir string) (string, error) {
	if ok, err := verifyRealDirChain(dir, "home", ".gemini", "antigravity-cli"); err != nil || !ok {
		return "", err
	}
	return filepath.Join(dir, "home", ".gemini", "antigravity-cli"), nil
}

// A crash before installation can leave credentials in a staging HOME.
func visitStaging(lock *os.File, visit func(string) error) error {
	for {
		entries, err := lock.ReadDir(16)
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
			if err := visit(filepath.Join(lock.Name(), entry.Name())); err != nil {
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

	if err := ctx.Err(); err != nil {
		return err
	}
	accountsDir := filepath.Join(a.dir, "accounts")
	exists, err := verifyRealDirChain(a.dir, "accounts")
	if err != nil {
		return err
	}
	var lock *os.File
	if exists {
		lock, err = tryAccountLock(filepath.Join(accountsDir, providerID), syscall.LOCK_EX)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		defer releaseAccount(lock)
	}

	if a.accountInUse(ctx, providerID) {
		return errAccountBusy
	}
	a.dropRuntime(providerID)
	if lock == nil {
		return nil
	}

	if hook := a.onBeforeDeleteRemove; hook != nil {
		hook(providerID)
	}

	root, err := os.OpenRoot(accountsDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.RemoveAll(providerID)
}

// Check after trying the exclusive lock so a writer never waits for an
// active ACP startup. A detached turn can outlive its plugin's lock.
func (a *Agent) accountInUse(ctx context.Context, id string) bool {
	a.mu.Lock()
	rt := a.accounts[id]
	a.mu.Unlock()
	return rt != nil && rt.acp.Busy() || acpagent.HasHeldTurn(ctx, a.cfg.Holds, a.holdKey(id), id)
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

func (a *Agent) runStatus(ctx context.Context, dir string, env []string, extraFiles ...*os.File) (email string, signedIn bool, err error) {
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
	cmd.ExtraFiles = extraFiles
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
