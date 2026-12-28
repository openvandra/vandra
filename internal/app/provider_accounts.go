package app

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// accountCleanupPrefix keys crash-safe deletion markers in sharePrivate.
	accountCleanupPrefix = "account-cleanup/"
	// maxAccountSignInCode bounds the authorization code or callback URL frame.
	maxAccountSignInCode = 4 << 10
	// accountDeleteTimeout bounds removing one deleted account's directory.
	accountDeleteTimeout = 30 * time.Second
)

// AgentAccounts is an Agent that manages local isolated accounts on this Node.
type AgentAccounts interface {
	// AgentAccounts reports whether local accounts are supported on this host.
	AgentAccounts() bool
	// AccountPlanLimits reads the plan usage of local account p (or the default
	// login when p is nil).
	AccountPlanLimits(ctx context.Context, p *Provider, afterTurn bool) ([]*apppb.LimitWindow, error)
	// AccountProbe checks whether local account providerID is signed in and,
	// when discover is true, learns its tier and model catalog.
	AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error)
	// AccountSignIn runs headless sign-in for providerID, invoking challenge
	// with the verification URL and waiting for the authorization code.
	AccountSignIn(ctx context.Context, providerID, expectedEmail string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error)
	// AccountDelete stops any runtime for providerID and removes its isolated directory.
	AccountDelete(ctx context.Context, providerID string) error
}

// AccountSwitcher is an AgentAccounts plugin that can transfer an idle started
// session between local accounts on this Node.
type AccountSwitcher interface {
	AgentAccounts
	// AccountSwitchSupported reports whether switching started sessions is supported on this host.
	AccountSwitchSupported() bool
	// AccountTransfer quiesces native on both accounts, copies whitelisted
	// per-session files atomically from fromProvider to toProvider (empty means
	// the default login), and authorizes toProvider as a pending target while
	// keeping fromProvider authorized until AccountTransferFinish.
	AccountTransfer(ctx context.Context, native, fromProvider, toProvider string) error
	// AccountTransferFinish promotes toProvider as sole owner when commit is
	// true, or clears the pending transfer when commit is false.
	AccountTransferFinish(ctx context.Context, native, fromProvider, toProvider string, commit bool) error
}

// isLocalAgentAccount reports whether kind is a Node-local agent account.
// Local agent accounts are never moved, synced, pooled, bridged, or offered on Exits.
func isLocalAgentAccount(k apppb.ProviderKind) bool {
	return k == apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT
}

func (a *App) supportsAgentAccounts(agent string) bool {
	aa, ok := as[AgentAccounts](a.agent(agent))
	return ok && aa.AgentAccounts()
}

func (a *App) supportsAgentAccountSwitch(agent string) bool {
	asw, ok := as[AccountSwitcher](a.agent(agent))
	return ok && asw.AgentAccounts() && asw.AccountSwitchSupported()
}

// nonAccountProviderCount counts provider rows excluding Node-local agent
// accounts, which do not enter sync, pools, bridges, Exits, or key files.
func (a *App) nonAccountProviderCount() (int, error) {
	if a.srv == nil {
		return 0, nil
	}
	var total int
	err := a.eachEntity(context.Background(), providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil || isLocalAgentAccount(p.GetKind()) {
			return
		}
		total++
	})
	return total, err
}

// accountOpState tracks exclusive Node-side operations on one local agent
// account, guarded by App.mu. Multiple turns may start concurrently (starting
// counter), while signing and deleting are mutually exclusive with starting,
// active turns, and each other. Probes and plan reads do not enter this gate.
const maxAccountOpWaiters = 1024

type accountOpState struct {
	starting  int
	switching int
	terminals int
	signing   bool
	deleting  bool
	waiters   map[string]struct{}
}

func (a *App) accountOpLocked(id string) *accountOpState {
	st := a.accountOps[id]
	if st == nil {
		st = &accountOpState{}
		a.accountOps[id] = st
	}
	return st
}

func (a *App) pruneAccountOpLocked(id string) {
	if st := a.accountOps[id]; st != nil && st.starting == 0 && st.switching == 0 && st.terminals == 0 && !st.signing && !st.deleting && len(st.waiters) == 0 {
		delete(a.accountOps, id)
	}
}

func (a *App) providerSigningIn(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.accountOps[id]
	return st != nil && (st.signing || st.deleting)
}

// providerHasActiveTurnLocked reports whether any active turn uses provider id.
// Called with a.mu held.
func (a *App) providerHasActiveTurnLocked(id string) bool {
	for _, t := range a.active {
		if t.ref.Provider != nil && t.ref.Provider.ID == id {
			return true
		}
	}
	return false
}

// beginAccountTurnStart reserves a local agent account from before step's
// state commit until start is inserted into a.active, refusing if a sign-in
// or deletion holds the account.
func (a *App) beginAccountTurnStart(id string) (refused string, ok bool) {
	return a.beginAccountTurnStartWait(id, "")
}

// beginAccountTurnStartWait atomically checks account occupancy and either
// claims a starting slot or registers waitSession on the same accountOps entry
// so it is touched once the blocking operation releases.
func (a *App) beginAccountTurnStartWait(id, waitSession string) (refused string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.accountOps[id]
	if st != nil && (st.signing || st.deleting) {
		if waitSession != "" {
			if st.waiters == nil {
				st.waiters = map[string]struct{}{}
			}
			if len(st.waiters) < maxAccountOpWaiters {
				st.waiters[waitSession] = struct{}{}
			}
		}
		if st.signing {
			return "account is signing in; retry after sign-in finishes", false
		}
		return "account is being removed", false
	}
	a.accountOpLocked(id).starting++
	return "", true
}

// beginAccountTurnStartForce records a reattaching turn whose process is
// already running in the plugin holder so delete/sign-in see it before
// insertion into a.active.
func (a *App) beginAccountTurnStartForce(id string) {
	a.mu.Lock()
	a.accountOpLocked(id).starting++
	a.mu.Unlock()
}

func (a *App) takeAccountOpWaitersLocked(id string) []string {
	st := a.accountOps[id]
	if st == nil || st.signing || st.deleting || len(st.waiters) == 0 {
		return nil
	}
	waiters := make([]string, 0, len(st.waiters))
	for sid := range st.waiters {
		waiters = append(waiters, sid)
	}
	st.waiters = nil
	a.pruneAccountOpLocked(id)
	return waiters
}

func (a *App) wakeAccountOpWaiters(waiters []string) {
	for _, sid := range waiters {
		a.touch(sid)
	}
}

func (a *App) endAccountTurnStart(id string) {
	a.mu.Lock()
	waiters := a.endAccountTurnStartLocked(id)
	a.mu.Unlock()
	a.wakeAccountOpWaiters(waiters)
}

func (a *App) endAccountTurnStartLocked(id string) []string {
	if st := a.accountOps[id]; st != nil && st.starting > 0 {
		st.starting--
		waiters := a.takeAccountOpWaitersLocked(id)
		a.pruneAccountOpLocked(id)
		return waiters
	}
	return nil
}

// beginAccountTerminal reserves a local agent account for the lifetime of an
// open live plugin terminal so sign-in, account switching, and removal cannot
// overlap with it.
func (a *App) beginAccountTerminal(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st := a.accountOps[id]; st != nil {
		if st.signing {
			return &state.Rejection{Code: "busy", Message: "account is signing in; retry after sign-in finishes"}
		}
		if st.deleting {
			return &state.Rejection{Code: "busy", Message: "account is being removed"}
		}
		if st.switching > 0 {
			return &state.Rejection{Code: "busy", Message: "a session is switching accounts; retry after it finishes"}
		}
	}
	a.accountOpLocked(id).terminals++
	return nil
}

func (a *App) endAccountTerminal(id string) {
	a.mu.Lock()
	var waiters []string
	if st := a.accountOps[id]; st != nil && st.terminals > 0 {
		st.terminals--
		waiters = a.takeAccountOpWaitersLocked(id)
		a.pruneAccountOpLocked(id)
	}
	a.mu.Unlock()
	a.wakeAccountOpWaiters(waiters)
}

// beginAccountSignIn atomically checks for conflicting operations or active
// turns and marks id as signing in. Never waits or cancels turns.
func (a *App) beginAccountSignIn(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st := a.accountOps[id]; st != nil {
		if st.signing {
			return &state.Rejection{Code: "busy", Message: "account is signing in already"}
		}
		if st.deleting {
			return &state.Rejection{Code: "busy", Message: "account is being removed"}
		}
		if st.starting > 0 {
			return &state.Rejection{Code: "busy", Message: "account has a turn starting; wait for it to finish before signing in"}
		}
		if st.switching > 0 {
			return &state.Rejection{Code: "busy", Message: "a session is switching accounts; wait for it to finish before signing in"}
		}
		if st.terminals > 0 {
			return &state.Rejection{Code: "busy", Message: "account has an open live terminal; close it before signing in"}
		}
	}
	if a.providerHasActiveTurnLocked(id) {
		return &state.Rejection{Code: "busy", Message: "account has a running turn; wait for it to finish before signing in"}
	}
	a.accountOpLocked(id).signing = true
	return nil
}

func (a *App) endAccountSignIn(id string) {
	a.mu.Lock()
	var waiters []string
	if st := a.accountOps[id]; st != nil {
		st.signing = false
		waiters = a.takeAccountOpWaitersLocked(id)
		a.pruneAccountOpLocked(id)
	}
	a.mu.Unlock()
	a.wakeAccountOpWaiters(waiters)
}

// beginAccountDelete atomically checks for conflicting operations or active
// turns and marks id as deleting. Never waits or cancels turns.
func (a *App) beginAccountDelete(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st := a.accountOps[id]; st != nil {
		if st.signing {
			return &state.Rejection{Code: "busy", Message: "account is signing in; cancel sign-in before removing it"}
		}
		if st.deleting {
			return &state.Rejection{Code: "busy", Message: "account is already being removed"}
		}
		if st.starting > 0 {
			return &state.Rejection{Code: "busy", Message: "account has a turn starting; stop it before removing the account"}
		}
		if st.switching > 0 {
			return &state.Rejection{Code: "busy", Message: "a session is switching accounts; wait for it to finish before removing the account"}
		}
		if st.terminals > 0 {
			return &state.Rejection{Code: "busy", Message: "account has an open live terminal; close it before removing the account"}
		}
	}
	if a.providerHasActiveTurnLocked(id) {
		return &state.Rejection{Code: "busy", Message: "account has a running turn; stop it before removing the account"}
	}
	a.accountOpLocked(id).deleting = true
	return nil
}

func (a *App) endAccountDelete(id string) {
	a.mu.Lock()
	var waiters []string
	if st := a.accountOps[id]; st != nil {
		st.deleting = false
		waiters = a.takeAccountOpWaitersLocked(id)
		a.pruneAccountOpLocked(id)
	}
	a.mu.Unlock()
	a.wakeAccountOpWaiters(waiters)
}

// providerSignIn serves channel "provider.signIn" for a permanent paired device.
// The sign-in URL and authorization code are relayed only on this channel and
// never written to persistent events, BoltDB, logs, sync, or error details.
func (a *App) providerSignIn(ctx context.Context, _ keywire.Peer, payload []byte, ch state.Channel) error {
	var m apppb.ProviderSignIn
	if proto.Unmarshal(payload, &m) != nil {
		return invalid("malformed payload")
	}
	id := m.GetProvider()
	if !validID(id) {
		return invalid("provider id must be 26 lowercase base32 characters")
	}

	var agentID, expectedEmail string
	var signingHeld bool
	defer func() {
		if signingHeld {
			a.endAccountSignIn(id)
		}
	}()
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, id)
		if err != nil {
			return err
		}
		if !isLocalAgentAccount(p.GetKind()) {
			return &state.Rejection{Code: "unsupported", Message: "provider does not support interactive sign-in"}
		}
		agentID = p.GetAgent()
		if !a.supportsAgentAccounts(agentID) {
			return &state.Rejection{Code: "unsupported", Message: "agent " + agentID + " does not support local accounts"}
		}
		expectedEmail = strings.TrimSpace(p.GetAccount().GetEmail())
		hadSignIn := p.GetState() == apppb.AgentState_AGENT_STATE_READY || p.GetAccount() != nil
		if hadSignIn && expectedEmail == "" {
			return &state.Rejection{Code: "invalid", Message: "re-login requires a known email; delete and recreate this account"}
		}
		if err := a.beginAccountSignIn(id); err != nil {
			return err
		}
		signingHeld = true
		return nil
	}); err != nil {
		return err
	}

	l, err := a.gens.acquire(ctx, agentID)
	if err != nil {
		return err
	}
	defer l.release()
	aa, ok := as[AgentAccounts](l.Agent)
	if !ok || !aa.AgentAccounts() {
		return &state.Rejection{Code: "unsupported", Message: "agent " + agentID + " does not support local accounts"}
	}

	var submitted atomic.Value
	res, err := aa.AccountSignIn(ctx, id, expectedEmail, func(chCtx context.Context, c SignInChallenge) (string, error) {
		if !ValidProviderSignInURL(c.URL) {
			return "", errors.New("invalid sign-in URL")
		}
		chMsg := &apppb.AgentSignInChallenge{Url: c.URL}
		if !c.Expires.IsZero() {
			chMsg.ExpiresMs = c.Expires.UnixMilli()
		}
		b, merr := proto.Marshal(&apppb.ProviderSignInEvent{
			Event: &apppb.ProviderSignInEvent_Challenge{Challenge: chMsg},
		})
		if merr != nil {
			return "", merr
		}
		if serr := ch.Send(chCtx, b); serr != nil {
			return "", serr
		}
		raw, rerr := ch.Recv(chCtx)
		if rerr != nil {
			return "", rerr
		}
		var reply apppb.ProviderSignInReply
		if proto.Unmarshal(raw, &reply) != nil {
			return "", errors.New("invalid authorization code")
		}
		code := strings.TrimSpace(reply.GetCode())
		if code == "" || len(code) > maxAccountSignInCode || strings.ContainsFunc(code, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return "", errors.New("invalid authorization code")
		}
		submitted.Store(code)
		return code, nil
	})
	if ctx.Err() != nil {
		return nil
	}
	signedIn := false
	problem := ""
	var verificationURL string
	if err != nil {
		problem = "sign-in failed"
	} else if res != nil {
		signedIn = res.GetSignedIn()
		problem = sanitizeSignInProblem(res.GetProblem())
		code, _ := submitted.Load().(string)
		if !signedIn && problem == "account verification required" && ValidProviderVerificationURL(res.GetVerificationUrl(), code) {
			verificationURL = res.GetVerificationUrl()
		}
	}

	var newVersion string
	if signedIn {
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			p, err := loadProvider(tx, id)
			if err != nil {
				return err
			}
			if !isLocalAgentAccount(p.GetKind()) || p.GetAgent() != agentID {
				return invalid("provider changed during sign-in")
			}
			p.Account = boundedAgentAccount(res.GetAccount())
			p.Restrictions = boundRestrictions(res.GetRestrictions())
			p.State = apppb.AgentState_AGENT_STATE_READY
			p.AccountModels = a.withFamilies(bounded(res.GetModels()))
			newVersion = newKeyVersion()
			p.KeyVersion = newVersion
			p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
			if err := clearLocalPlan(tx, id); err != nil {
				return err
			}
			b, err := proto.Marshal(p)
			if err != nil {
				return err
			}
			return tx.Put(providers, id, b)
		}); err != nil {
			signedIn, problem = false, "sign-in failed"
		} else {
			a.plans.cancel(id)
			a.triggerAccountPlanRead(agentID, id, newVersion)
		}
	}

	doneBytes, err := proto.Marshal(&apppb.ProviderSignInEvent{
		Event: &apppb.ProviderSignInEvent_Done{Done: &apppb.AgentSignInDone{
			SignedIn:        signedIn,
			Problem:         problem,
			VerificationUrl: verificationURL,
		}},
	})
	if err != nil {
		return err
	}
	return ch.Send(ctx, doneBytes)
}

// ValidProviderSignInURL restricts local account links to Google's HTTPS
// origin, including when opened by a browser or printed in a terminal.
func ValidProviderSignInURL(raw string) bool {
	return ValidProviderVerificationURL(raw, "")
}

var (
	fieldSeparators = strings.NewReplacer("_", "", "-", "")
	callbackCode    = regexp.MustCompile(`(?i)[?#&]code=([^&#]*)`)
	escapedOctet    = regexp.MustCompile(`%[[:xdigit:]]{2}`)
)

// ValidProviderVerificationURL also excludes credentials echoed by the
// login process. The reply may be a code or a complete callback URL.
func ValidProviderVerificationURL(raw, submitted string) bool {
	if len(raw) > maxSignInURL || !strings.HasPrefix(raw, "https://accounts.google.com/") || !utf8.ValidString(raw) {
		return false
	}
	for _, r := range raw {
		if r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	if _, err := url.Parse(raw); err != nil {
		return false
	}
	if match := callbackCode.FindStringSubmatch(submitted); match != nil {
		submitted = match[1]
	} else if strings.Contains(submitted, "://") {
		return false
	}
	code, err := url.PathUnescape(submitted)
	if err != nil {
		return false
	}
	// A continuation parameter can itself contain an escaped callback.
	// Reject deeper nesting instead of repeatedly decoding untrusted input.
	for range 4 {
		if code != "" && (strings.Contains(raw, code) || strings.Contains(raw, submitted)) {
			return false
		}
		for field := range strings.FieldsFuncSeq(raw, func(r rune) bool { return strings.ContainsRune("?#&;", r) }) {
			name, _, _ := strings.Cut(field, "=")
			switch fieldSeparators.Replace(strings.ToLower(name)) {
			case "code", "authcode", "authorizationcode", "devicecode", "usercode", "codeverifier",
				"token", "accesstoken", "refreshtoken", "idtoken", "oauthtoken", "authtoken",
				"bearertoken", "sessiontoken", "clientsecret", "apikey", "password", "passwd":
				return false
			}
		}
		if !escapedOctet.MatchString(raw) {
			return true
		}
		raw, err = url.PathUnescape(raw)
		if err != nil {
			return false
		}
	}
	return false
}

// sanitizeSignInProblem maps plugin problem text to an allowlisted fixed
// message so raw output, URLs, codes, or credential paths can never escape.
func sanitizeSignInProblem(problem string) string {
	switch problem {
	case "",
		"sign-in canceled",
		"sign-in timed out",
		"sign-in failed",
		"invalid sign-in URL",
		"isolated home is already signed in",
		"sign-in did not write an isolated credential file",
		"default sign-in changed during login; aborted to avoid overwriting it",
		"signed in with a different email; keeping the existing login",
		"re-login requires a known email; delete and recreate this account",
		"invalid authorization code",
		"authorization code is invalid or expired",
		"account verification required",
		"could not complete authorization. Request a new code and try again",
		"could not start sign-in. Try again",
		"account sign-in already in progress",
		"sign-in failed and restoring the previous login failed; sign in again or recreate this account":
		return problem
	default:
		return "sign-in failed"
	}
}

func boundedAgentAccount(in *apppb.AgentAccount) *apppb.AgentAccount {
	if in == nil {
		return nil
	}
	return &apppb.AgentAccount{
		Label: truncate(in.GetLabel(), maxModelText),
		Email: truncate(in.GetEmail(), maxModelText),
	}
}

// queueLocalAccountProbe asynchronously probes local agent accounts for
// agentFilter (or all agents when empty) with model discovery enabled.
func (a *App) queueLocalAccountProbe(agentFilter string) {
	a.mu.Lock()
	run := a.runCtx
	a.mu.Unlock()
	if run == nil {
		return
	}
	a.turns.Go(func() {
		a.probeLocalAccounts(run, agentFilter, true)
	})
}

// probeLocalAccounts checks local agent accounts for agentFilter (empty = all)
// and updates their stored Account, State, Restrictions, and cached models.
func (a *App) probeLocalAccounts(ctx context.Context, agentFilter string, discover bool) {
	type target struct {
		id, agent, version string
	}
	var list []target
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil || !isLocalAgentAccount(p.GetKind()) {
			return
		}
		if agentFilter != "" && p.GetAgent() != agentFilter {
			return
		}
		list = append(list, target{id: p.GetId(), agent: p.GetAgent(), version: p.GetKeyVersion()})
	}); err != nil {
		return
	}
	for _, item := range list {
		if ctx.Err() != nil {
			return
		}
		if a.providerSigningIn(item.id) {
			continue
		}
		a.probeOneLocalAccount(ctx, item.agent, item.id, item.version, discover)
	}
}

type accountProbeKey struct {
	id, version string
}

type accountProbe struct {
	done     chan struct{}
	discover bool
}

// A queued probe may have waited behind an update or a sign-in.
func (a *App) probeTarget(tx state.Tx, gen *generation, key accountProbeKey) (*apppb.Provider, error) {
	if a.gens.currentOf(gen.ID) != gen || a.providerSigningIn(key.id) {
		return nil, nil
	}
	p, err := loadProvider(tx, key.id)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !isLocalAgentAccount(p.GetKind()) || p.GetAgent() != gen.ID || p.GetKeyVersion() != key.version {
		return nil, nil
	}
	return p, nil
}

func (a *App) accountForProbe(ctx context.Context, gen *generation, key accountProbeKey) *apppb.Provider {
	var p *apppb.Provider
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		p, err = a.probeTarget(tx, gen, key)
		return err
	}); err != nil {
		return nil
	}
	return p
}

// serialGate runs per-account plugin calls one at a time. Each call holds the
// slot only until it returns or its timeout expires; if the plugin still has
// not returned, the slot moves on, late results are discarded, and the same
// account will not start another call until the stuck one returns.
type serialGate struct {
	mu   sync.Mutex
	slot chan struct{}
	busy map[string]bool
}

func runSerial[T any](ctx context.Context, g *serialGate, id string, timeout time.Duration, fn func(context.Context) (T, error)) (T, bool, error) {
	var zero T
	g.mu.Lock()
	if g.busy[id] {
		g.mu.Unlock()
		return zero, false, nil
	}
	if g.slot == nil {
		g.slot = make(chan struct{}, 1)
	}
	slot := g.slot
	g.mu.Unlock()

	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return zero, false, ctx.Err()
	}

	g.mu.Lock()
	if g.busy[id] {
		g.mu.Unlock()
		<-slot
		return zero, false, nil
	}
	if g.busy == nil {
		g.busy = map[string]bool{}
	}
	g.busy[id] = true
	g.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type outcome struct {
		val T
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := fn(callCtx)
		g.mu.Lock()
		delete(g.busy, id)
		g.mu.Unlock()
		done <- outcome{v, err}
	}()

	select {
	case out := <-done:
		<-slot
		if callCtx.Err() != nil {
			return zero, true, callCtx.Err()
		}
		return out.val, true, out.err
	case <-callCtx.Done():
		<-slot
		return zero, true, callCtx.Err()
	}
}

func (a *App) probeOneLocalAccount(ctx context.Context, agentID, providerID, versionBefore string, discover bool) {
	gen := a.gens.currentOf(agentID)
	if gen == nil {
		return
	}
	key := accountProbeKey{providerID, versionBefore}
	// A refresh can share another refresh, but must follow a startup
	// check through its writeback before asking for the newer catalog.
	a.mu.Lock()
	prev := gen.accountProbes[key]
	if prev.done != nil && (prev.discover || !discover) {
		a.mu.Unlock()
		return
	}
	done := make(chan struct{})
	gen.accountProbes[key] = accountProbe{done, discover}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if gen.accountProbes[key].done == done {
			delete(gen.accountProbes, key)
		}
		close(done)
		a.mu.Unlock()
	}()
	if prev.done != nil {
		select {
		case <-prev.done:
		case <-ctx.Done():
			return
		}
	}
	res, ran, err := runSerial(ctx, &gen.accountProbeGate, providerID, offerTimeout, func(probeCtx context.Context) (*apppb.PluginAccountProbeResult, error) {
		held, err := a.gens.acquire(probeCtx, agentID)
		if err != nil {
			return nil, err
		}
		defer held.release()
		if held.generation != gen || a.accountForProbe(probeCtx, gen, key) == nil {
			return nil, nil
		}
		aa, ok := as[AgentAccounts](held.Agent)
		if !ok || !aa.AgentAccounts() {
			return nil, nil
		}
		return aa.AccountProbe(probeCtx, providerID, discover)
	})
	if !ran {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("local agent account probe failed", "agent", agentID, "provider", providerID)
		}
		return
	}
	if ctx.Err() != nil || res == nil {
		return
	}
	var cancelPlan, refresh bool
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := a.probeTarget(tx, gen, key)
		if err != nil || p == nil {
			return err
		}
		if res.GetSignedOut() {
			if p.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
				return nil
			}
			p.State = apppb.AgentState_AGENT_STATE_SIGNED_OUT
			p.KeyVersion = newKeyVersion()
			p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
			cancelPlan = true
			if err := tx.Delete(limits, providerID); err != nil {
				return err
			}
			return putMessage(tx, providers, providerID, p)
		}
		prevAccount, prevState := p.GetAccount(), p.GetState()
		prevRestrictions := p.GetRestrictions()
		acct := boundedAgentAccount(res.GetAccount())
		if acct != nil && acct.GetEmail() == "" && prevAccount.GetEmail() != "" {
			acct.Email = prevAccount.GetEmail()
		}
		p.Account = acct
		p.Restrictions = boundRestrictions(res.GetRestrictions())
		p.State = apppb.AgentState_AGENT_STATE_READY
		// A probe's snapshot can be older or newer than a turn's. Let the
		// same reader fetch the plugin's current catalog in either case.
		models := a.withFamilies(bounded(res.GetModels()))
		changed := prevState != p.State || !proto.Equal(prevAccount, p.Account) || !proto.Equal(prevRestrictions, p.Restrictions)
		if len(models) > 0 {
			if gen.sessionModels != nil {
				// Even a matching row can be overwritten by an older read.
				refresh = true
			} else if !modelsEqual(p.AccountModels, models) {
				// Agents without a cache reader can only report models here.
				p.AccountModels, changed = models, true
			}
		}
		if !changed {
			return nil
		}
		p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
		return putMessage(tx, providers, providerID, p)
	}); err != nil {
		if ctx.Err() == nil {
			slog.Warn("local agent account state not saved", "agent", agentID, "provider", providerID)
		}
	} else if refresh {
		a.refreshAccountCatalog(gen, key)
	}
	if cancelPlan {
		a.plans.cancel(providerID)
	}
}

func modelsEqual(a, b []*apppb.Model) bool {
	return slices.EqualFunc(a, b, func(x, y *apppb.Model) bool { return proto.Equal(x, y) })
}

func queueAccountCleanup(tx state.Tx, agent, providerID string) error {
	return tx.Put(sharePrivate, accountCleanupPrefix+agent+"/"+providerID, []byte(providerID))
}

func (a *App) accountCleanupLoop(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	a.runAccountCleanups(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.runAccountCleanups(ctx)
		case <-a.accountCleanups:
			a.runAccountCleanups(ctx)
		}
	}
}

func (a *App) runAccountCleanups(ctx context.Context) {
	// Serialize behind any committing deleteProvider transaction that signaled
	// accountCleanups before its BoltDB write transaction finished committing.
	if err := a.srv.Update(ctx, func(state.Tx) error { return nil }); err != nil {
		return
	}
	type pending struct {
		key, agent, id string
	}
	var items []pending
	var after uint64
	for {
		page, err := a.srv.Read(ctx, sharePrivate, after, sessionPage, 4<<20)
		if err != nil {
			return
		}
		for _, row := range page.Rows {
			after = row.Version
			if row.Deleted {
				continue
			}
			rest, ok := strings.CutPrefix(row.ID, accountCleanupPrefix)
			if !ok {
				continue
			}
			agent, id, ok := strings.Cut(rest, "/")
			if !ok || !validAgentID(agent) || !validID(id) {
				continue
			}
			items = append(items, pending{key: row.ID, agent: agent, id: id})
		}
		if len(page.Rows) == 0 || after >= page.Head {
			break
		}
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		cleanCtx, cancel := context.WithTimeout(ctx, accountDeleteTimeout)
		// Re-verify the provider row is genuinely absent before deleting its
		// isolated directory on disk.
		var stillExists bool
		if err := a.srv.Update(cleanCtx, func(tx state.Tx) error {
			_, ok, err := tx.Get(providers, item.id)
			if err != nil {
				return err
			}
			stillExists = ok
			if ok {
				return tx.Delete(sharePrivate, item.key)
			}
			return nil
		}); err != nil {
			cancel()
			continue
		}
		if stillExists {
			cancel()
			continue
		}
		held, err := a.gens.acquire(cleanCtx, item.agent)
		if err != nil {
			cancel()
			continue
		}
		aa, ok := as[AgentAccounts](held.Agent)
		var delErr error
		if ok && aa.AgentAccounts() {
			delErr = aa.AccountDelete(cleanCtx, item.id)
		}
		held.release()
		cancel()
		if delErr != nil {
			if ctx.Err() == nil {
				slog.Warn("local agent account directory cleanup failed", "agent", item.agent, "provider", item.id)
			}
			continue
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			return tx.Delete(sharePrivate, item.key)
		})
	}
}

// markLocalAccountExpired records an OAuth expiry for a local agent account
// without touching the default agent row, rotating its version stamp, deleting
// only limits/<id>, and persisting plan-login/<id> = expired.
func (a *App) markLocalAccountExpired(tx state.Tx, agentID, providerID, version string) (bool, error) {
	p, err := loadProvider(tx, providerID)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isLocalAgentAccount(p.GetKind()) || p.GetAgent() != agentID || p.GetKeyVersion() != version {
		return false, nil
	}
	p.State = apppb.AgentState_AGENT_STATE_SIGNED_OUT
	p.KeyVersion = newKeyVersion()
	p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
	b, err := proto.Marshal(p)
	if err != nil {
		return false, err
	}
	if err := tx.Put(providers, providerID, b); err != nil {
		return false, err
	}
	if err := tx.Delete(limits, providerID); err != nil {
		return false, err
	}
	if err := putMessage(tx, sharePrivate, planLoginKey+providerID, &apppb.PlanLogin{
		Status:       apppb.PlanLogin_expired,
		ObservedAtMs: time.Now().UnixMilli(),
	}); err != nil {
		return false, err
	}
	return true, nil
}

// updateLocalAccountFromTurn updates a local agent account's stored Account,
// State, and Restrictions from a turn's Output.Account callback without
// touching the default agent row.
func (a *App) updateLocalAccountFromTurn(tx state.Tx, agentID, providerID, version string, account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) (*apppb.Provider, error) {
	p, err := loadProvider(tx, providerID)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !isLocalAgentAccount(p.GetKind()) || p.GetAgent() != agentID || p.GetKeyVersion() != version {
		return p, nil
	}
	prevAccount, prevState, prevRestrictions := p.GetAccount(), p.GetState(), p.GetRestrictions()
	nextAccount := boundedAgentAccount(account)
	if nextAccount != nil && nextAccount.GetEmail() == "" && prevAccount.GetEmail() != "" {
		nextAccount.Email = prevAccount.GetEmail()
	}
	if nextAccount != nil {
		p.Account = nextAccount
		p.State = apppb.AgentState_AGENT_STATE_READY
	}
	p.Restrictions = boundRestrictions(restrictions)
	if prevState == p.GetState() && proto.Equal(prevAccount, p.GetAccount()) && proto.Equal(prevRestrictions, p.GetRestrictions()) {
		return p, nil
	}
	p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
	b, err := proto.Marshal(p)
	if err != nil {
		return nil, err
	}
	return p, tx.Put(providers, providerID, b)
}

func (a *App) triggerAccountPlanRead(agentID, providerID, version string) {
	a.mu.Lock()
	run := a.runCtx
	a.mu.Unlock()
	if run == nil {
		return
	}
	if a.plans.start(providerID, version, "") {
		go a.readAccountPlansAsked(run, agentID, providerID)
	}
}

// Coalesce overlapping requests into one more read after writeback.
func (a *App) refreshAccountCatalog(gen *generation, key accountProbeKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	run := a.runCtx
	if run == nil {
		return
	}
	if _, running := gen.accountReads[key]; running {
		gen.accountReads[key] = true
		return
	}
	gen.accountReads[key] = false
	a.turns.Go(func() {
		for {
			a.readAccountCatalog(run, gen, key)
			a.mu.Lock()
			if !gen.accountReads[key] {
				delete(gen.accountReads, key)
				a.mu.Unlock()
				return
			}
			gen.accountReads[key] = false
			a.mu.Unlock()
		}
	})
}

func (a *App) readAccountCatalog(run context.Context, gen *generation, key accountProbeKey) {
	ctx, cancel := context.WithTimeout(run, 5*time.Second)
	defer cancel()
	held, err := a.gens.acquire(ctx, gen.ID)
	if err != nil {
		return
	}
	defer held.release()
	if held.generation != gen || a.accountForProbe(ctx, gen, key).GetState() != apppb.AgentState_AGENT_STATE_READY {
		return
	}
	list, err := gen.sessionModels.AccountModels(ctx, key.id)
	if err != nil || len(list) == 0 {
		return
	}
	list = a.withFamilies(bounded(list))
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := a.probeTarget(tx, gen, key)
		if err != nil || p.GetState() != apppb.AgentState_AGENT_STATE_READY || modelsEqual(p.AccountModels, list) {
			return err
		}
		p.AccountModels = list
		p.UpdatedMs = max(time.Now().UnixMilli(), p.GetUpdatedMs()+1)
		return putMessage(tx, providers, key.id, p)
	})
}
