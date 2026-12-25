//go:build linux || darwin

package agyacp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	oauthTokenFile       = "antigravity-oauth-token"
	oauthTokenBackupFile = "antigravity-oauth-token.prev"
	maxSignInURL         = 2048
	maxSignInCode        = 4 << 10
	maxSignInOutput      = 64 << 10
	maxStatusOutput      = 32 << 10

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
	errSignInBusy            = "account sign-in already in progress"
)

var (
	xdgVars = []string{
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"XDG_CACHE_HOME",
		"XDG_STATE_HOME",
	}
	ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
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

func (a *Agent) runtimeForID(ctx context.Context, id string, allowDuringSignIn bool) (*accountRuntime, error) {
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
		if a.deleting[id] {
			a.mu.Unlock()
			return nil, errAccountBusy
		}
		if !allowDuringSignIn && a.signing[id] != nil {
			a.mu.Unlock()
			return nil, errAccountBusy
		}
		if rt := a.accounts[id]; rt != nil {
			a.mu.Unlock()
			return rt, nil
		}
		if waitCh := a.initWait[id]; waitCh != nil {
			a.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		waitCh := make(chan struct{})
		a.initWait[id] = waitCh
		a.mu.Unlock()

		var rt *accountRuntime
		var initErr error
		if hook := a.onBeforeInit; hook != nil {
			hook(id)
		}
		if !allowDuringSignIn {
			_ = a.recoverAccountToken(id)
		}
		acctDir, acctHome, settingsDir, wrapperBin, err := a.prepareAccountHome(id, a.wrapOS == "darwin")
		if err != nil {
			initErr = err
		} else {
			planEnv := a.accountEnv(acctHome, "")
			acpEnv := a.accountEnv(acctHome, wrapperBin)
			rt, initErr = a.newRuntime(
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
		}

		a.mu.Lock()
		delete(a.initWait, id)
		close(waitCh)
		if a.closed {
			a.mu.Unlock()
			if rt != nil {
				rt.close()
			}
			return nil, errors.New("agy-acp: agent is closed")
		}
		if a.deleting[id] || (!allowDuringSignIn && a.signing[id] != nil) {
			a.mu.Unlock()
			if rt != nil {
				rt.close()
			}
			return nil, errAccountBusy
		}
		if initErr != nil {
			a.mu.Unlock()
			return nil, initErr
		}
		a.accounts[id] = rt
		a.mu.Unlock()
		return rt, nil
	}
}

// AccountProbe checks whether the isolated account is signed in, updates its
// email, and when discover is true learns its tier and model catalog.
func (a *Agent) AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	return a.accountProbe(ctx, providerID, discover, false)
}

func (a *Agent) accountProbe(ctx context.Context, providerID string, discover, allowDuringSignIn bool) (*apppb.PluginAccountProbeResult, error) {
	if !uri.ValidID(providerID) {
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
	if a.deleting[providerID] || (!allowDuringSignIn && a.signing[providerID] != nil) {
		a.mu.Unlock()
		return nil, errAccountBusy
	}
	a.mu.Unlock()
	if !allowDuringSignIn {
		if hook := a.onBeforeProbeRead; hook != nil {
			hook(providerID)
		}
	}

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

	exists, err := verifyRealDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return nil, err
	}
	if !exists {
		clearCachedEmail()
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
		clearCachedEmail()
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}

	planEnv := a.accountEnv(acctHome, "")
	email, signedIn, err := a.runStatus(ctx, acctDir, planEnv)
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
// matching on re-login, and atomically moves the credential file into place.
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
	if problem := a.runSignInProcess(signCtx, stagingDir, stagingEnv, challenge); problem != "" {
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

	// Atomic commit with in-directory backup and rollback:
	//   1) If an old token exists, keep it at oauthTokenBackupFile (0600) in
	//      the same settingsDir before renaming the staged token into place.
	//   2) Verify the swapped token in acctHome; if post-swap verification
	//      fails or signCtx is canceled, atomically rename .prev back.
	//   3) Remove .prev only right before returning SignedIn: true.
	a.dropRuntime(providerID)
	targetSettings, err := ensureDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	hadPrev, _, err := lstatTokenFile(targetSettings)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if _, _, err := lstatRegularFile(targetSettings, oauthTokenBackupFile); err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	relFrom := filepath.Join(stagingName, "home", ".gemini", "antigravity-cli", oauthTokenFile)
	relTo := filepath.Join("home", ".gemini", "antigravity-cli", oauthTokenFile)
	relPrev := filepath.Join("home", ".gemini", "antigravity-cli", oauthTokenBackupFile)

	rollback := func() error {
		a.dropRuntime(providerID)
		r, rerr := os.OpenRoot(acctDir)
		if rerr != nil {
			return rerr
		}
		defer func() { _ = r.Close() }()
		if hadPrev {
			return r.Rename(relPrev, relTo)
		}
		if err := r.Remove(relTo); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	root, err := os.OpenRoot(acctDir)
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	stagedHash, err := hashRootRegularFile(root, relFrom)
	if err != nil {
		_ = root.Close()
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}
	if hadPrev {
		if err := os.Chmod(filepath.Join(targetSettings, oauthTokenFile), 0o600); err != nil {
			_ = root.Close()
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
		if err := root.Rename(relTo, relPrev); err != nil {
			_ = root.Close()
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
		if err := os.Chmod(filepath.Join(targetSettings, oauthTokenBackupFile), 0o600); err != nil {
			_ = root.Close()
			if rollback() != nil {
				return &apppb.PluginAccountSignInResult{Problem: errSignInRollbackFailed}, nil
			}
			return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
		}
	}
	renameErr := root.Rename(relFrom, relTo)
	_ = root.Close()
	if renameErr != nil {
		if rollback() != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInRollbackFailed}, nil
		}
		return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
	}

	postSwapFail := func(defaultProblem string) *apppb.PluginAccountSignInResult {
		if rollback() != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInRollbackFailed}
		}
		if signCtx.Err() != nil {
			return &apppb.PluginAccountSignInResult{Problem: errSignInCanceled}
		}
		return &apppb.PluginAccountSignInResult{Problem: defaultProblem}
	}

	if hook := a.onAfterTokenSwap; hook != nil {
		if herr := hook(signCtx, providerID); herr != nil {
			return postSwapFail(errSignInFailed), nil
		}
	}
	if signCtx.Err() != nil {
		return postSwapFail(errSignInCanceled), nil
	}

	// Post-swap lightweight status verification in acctHome to confirm the
	// swapped credential file is readable and active before discarding .prev.
	postRes, err := a.accountProbe(signCtx, providerID, false, true)
	if err != nil || postRes == nil || postRes.GetSignedOut() {
		return postSwapFail(errSignInFailed), nil
	}

	if hadPrev {
		r, rerr := os.OpenRoot(acctDir)
		if rerr != nil {
			return postSwapFail(errSignInFailed), nil
		}
		rmErr := r.Remove(relPrev)
		if rmErr != nil {
			if errors.Is(rmErr, os.ErrNotExist) {
				gotHash, herr := hashRootRegularFile(r, relTo)
				_ = r.Close()
				if herr != nil || gotHash != stagedHash {
					return &apppb.PluginAccountSignInResult{Problem: errSignInFailed}, nil
				}
			} else {
				_ = r.Close()
				return postSwapFail(errSignInFailed), nil
			}
		} else {
			_ = r.Close()
		}
	}
	_ = os.RemoveAll(stagingDir)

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

// recoverAllAccountTokens scans plugin accounts at startup and restores any
// leftover oauthTokenBackupFile (.prev) left by a crash during re-login.
//
// Crash-recovery invariant: .prev is created right before renaming the staged
// token over oauthTokenFile, and removed only after post-swap verification
// succeeds and right before returning SignedIn: true to the Node. Therefore:
//   - Crash after renaming old -> .prev and before renaming staged -> token:
//     token is missing and .prev holds the old login -> rename .prev -> token.
//   - Crash after renaming staged -> token and before removing .prev:
//     Node never received SignedIn: true, so .prev still matches Node state ->
//     rename .prev -> token to roll back the uncommitted swap.
//   - Crash after removing .prev:
//     .prev is absent -> keep the committed new token as-is.
func (a *Agent) recoverAllAccountTokens() {
	if a.dir == "" {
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
	exists, err := verifyRealDirChain(a.dir, "accounts", providerID, "home", ".gemini", "antigravity-cli")
	if err != nil || !exists {
		return err
	}
	acctDir := filepath.Join(a.dir, "accounts", providerID)
	settingsDir := filepath.Join(acctDir, "home", ".gemini", "antigravity-cli")
	prevExists, _, err := lstatRegularFile(settingsDir, oauthTokenBackupFile)
	if err != nil || !prevExists {
		return err
	}
	if _, _, err := lstatTokenFile(settingsDir); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(settingsDir, oauthTokenBackupFile), 0o600); err != nil {
		return err
	}
	root, err := os.OpenRoot(acctDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	relPrev := filepath.Join("home", ".gemini", "antigravity-cli", oauthTokenBackupFile)
	relTo := filepath.Join("home", ".gemini", "antigravity-cli", oauthTokenFile)
	return root.Rename(relPrev, relTo)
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

	type waitResult struct{ err error }
	waitCh := make(chan waitResult, 1)
	go func() {
		waitCh <- waitResult{err: cmd.Wait()}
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
			if p := ctxProblem(); p != errSignInFailed {
				return p
			}
			return errSignInCanceled
		}
		rawCode = ce.code
	case <-waitCh:
		chCancel()
		<-codeCh
		finish(true)
		return ctxProblem()
	case <-lctx.Done():
		chCancel()
		<-codeCh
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

	waitRes := <-waitCh
	finish(true)
	if !stop() {
		return ctxProblem()
	}
	if waitRes.err != nil {
		return errSignInFailed
	}
	return ""
}

// readSignInURL scans stdout up to maxSignInOutput bytes for the first URL
// line, strips ANSI escape codes and trailing punctuation, and validates it
// strictly as https://accounts.google.com/...
func readSignInURL(r io.Reader) (authURL, problem string) {
	br := bufio.NewReader(io.LimitReader(r, maxSignInOutput))
	for {
		line, err := br.ReadString('\n')
		cleaned := strings.TrimSpace(ansiPattern.ReplaceAllString(line, ""))
		if candidate := extractURLCandidate(cleaned); candidate != "" {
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
		trimmed := strings.TrimLeft(field, `(<[{"'`)
		trimmed = strings.TrimRight(trimmed, `.,;:!?)]}>"'`)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
			return trimmed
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
	return lstatRegularFile(settingsDir, oauthTokenFile)
}

func lstatRegularFile(dir, name string) (exists bool, size int64, err error) {
	fi, err := os.Lstat(filepath.Join(dir, name))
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

func hashRootRegularFile(root *os.Root, rel string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	fi, err := root.Lstat(rel)
	if err != nil {
		return zero, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return zero, errors.New("agy-acp: credential path is not a regular file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return zero, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, 1<<20)); err != nil {
		return zero, err
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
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
