package app

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// MaxLimitClockSkew tolerates small clock differences between plan sources.
const MaxLimitClockSkew = 2 * time.Minute

// MaxLimitWindows bounds both an observation and a provider's stored windows.
const MaxLimitWindows = 8

// ValidLimitWindow checks an agent observation before it enters the store.
func ValidLimitWindow(w *apppb.LimitWindow) bool {
	return w != nil && w.GetId() != "" && len(w.GetId()) <= 128 && printable(w.GetId()) &&
		w.GetLabel() != "" && len(w.GetLabel()) <= 128 && printable(w.GetLabel()) &&
		w.GetKind() >= apppb.LimitKind_LIMIT_KIND_FIVE_HOUR && w.GetKind() <= apppb.LimitKind_LIMIT_KIND_OTHER &&
		w.GetStatus() >= apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED && w.GetStatus() <= apppb.LimitStatus_LIMIT_STATUS_REACHED &&
		len(w.GetGroup()) <= 128 && printable(w.GetGroup()) &&
		w.GetResetsAtMs() >= 0 && (w.UsedFraction == nil || !math.IsNaN(w.GetUsedFraction()) && !math.IsInf(w.GetUsedFraction(), 0) && w.GetUsedFraction() >= 0)
}

// UnreadLimitWindow stands, in an observation, for a window the agent saw
// but could not read, or for a whole event it could not read. It is never
// kept; the Node notes on the plan that a window was dropped.
func UnreadLimitWindow(name string) *apppb.LimitWindow {
	return &apppb.LimitWindow{Id: name}
}

func unread(w *apppb.LimitWindow) bool {
	return w != nil && w.GetLabel() == "" && w.GetKind() == apppb.LimitKind_LIMIT_KIND_UNSPECIFIED
}

// Limits keeps the usable windows of a limits event and notes that the
// event arrived, and whether any of its windows was dropped, so a plan
// whose windows stop changing shows whether its agent stopped reporting,
// reported none, or reported windows that could not be kept.
func (o *output) Limits(windows []*apppb.LimitWindow) error {
	if o.t.pool != nil {
		o.Submitted()
	}
	if o.t.planless {
		slog.Info("limits event not kept", "session", o.id, "received", len(windows), "kept", 0, "reason", "planless")
		return nil
	}
	kept, dropped := usableLimits("session", o.id, windows)
	o.t.noteLimits(kept)
	var agent string
	var got limitsOutcome
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		agent = s.GetAgent()
		got, err = observeLimitsEvent(tx, agent, o.t.ref.Provider, o.t.homeVersion, kept, dropped)
		return err
	})
	logLimitsEvent("session", o.id, agent, len(kept), dropped, got, err)
	return err
}

// limitsOutcome says where a limits event was kept, or why it was not.
type limitsOutcome struct{ plan, skipped string }

// logLimitsEvent notes, in the Node's log, each limits event and what
// became of it, so a plan whose readings stop can be told from one whose
// agent stopped reporting. Only counts and ids, never usage.
func logLimitsEvent(key, value, agent string, kept int, dropped bool, got limitsOutcome, err error) {
	switch {
	case err != nil:
		slog.Warn("limits event not kept", key, value, "agent", agent, "kept", kept, "dropped", dropped, "reason", limitsFailure(err))
	case got.plan == "":
		slog.Info("limits event not kept", key, value, "agent", agent, "kept", kept, "reason", got.skipped)
	default:
		slog.Info("limits event", key, value, "agent", agent, "plan", got.plan, "kept", kept, "dropped", dropped)
	}
}

func limitsFailure(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	default:
		return "store"
	}
}

// usableLimits keeps, of an observation, each valid window the first time
// it is named, up to MaxLimitWindows, and says whether any was left out.
// The agent has already logged the windows it could not read; others are
// logged here, by count only.
func usableLimits(key, value string, windows []*apppb.LimitWindow) ([]*apppb.LimitWindow, bool) {
	kept := make([]*apppb.LimitWindow, 0, min(len(windows), MaxLimitWindows))
	seen := map[string]bool{}
	invalid := 0
	for _, w := range windows {
		if unread(w) {
			continue
		}
		if len(kept) == MaxLimitWindows || !ValidLimitWindow(w) || seen[w.GetId()] {
			invalid++
			continue
		}
		seen[w.GetId()] = true
		kept = append(kept, w)
	}
	if invalid > 0 {
		slog.Warn("limit windows dropped", key, value, "received", len(windows), "kept", len(kept), "invalid", invalid)
	}
	return kept, len(kept) < len(windows)
}

// validLimits checks an observation as a whole: a few windows, each valid
// and named once.
func validLimits(windows []*apppb.LimitWindow) bool {
	if len(windows) == 0 || len(windows) > MaxLimitWindows {
		return false
	}
	seen := map[string]bool{}
	for _, w := range windows {
		if !ValidLimitWindow(w) || seen[w.GetId()] {
			return false
		}
		seen[w.GetId()] = true
	}
	return true
}

// Keep the reset marker across Node and Exit restarts. No account
// identifier is needed by the child to invalidate its own bridge reports.
const homePlanVersion = "home-plan-version/"

func clearHomePlan(tx state.Tx, id string) error {
	if err := clearLocalPlan(tx, "home:"+id); err != nil {
		return err
	}
	return tx.Put(sharePrivate, homePlanVersion+id, []byte(newKeyVersion()))
}

// A read or turn can finish after its account has been replaced.
func currentHomePlan(tx state.Tx, agent, version string) (bool, error) {
	current, _, err := tx.Get(sharePrivate, homePlanVersion+agent)
	if err != nil || string(current) != version {
		return false, err
	}
	row, err := loadAgent(tx, agent)
	return row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT, err
}

// observeLimits keeps windows as agent saw them through p, nil for its
// own sign-in: only an account's plan, or the sign-in's, has limits.
func observeLimits(tx state.Tx, agent string, p *Provider, version string, windows []*apppb.LimitWindow) error {
	_, err := observeLimitsEvent(tx, agent, p, version, windows, false)
	return err
}

// observeLimitsEvent keeps windows as observeLimits does and notes, on
// the plan, the event and whether it dropped windows.
func observeLimitsEvent(tx state.Tx, agent string, p *Provider, version string, windows []*apppb.LimitWindow, dropped bool) (limitsOutcome, error) {
	id, skipped, err := currentPlanID(tx, agent, p, version)
	if err != nil || id == "" {
		return limitsOutcome{skipped: skipped}, err
	}
	row := &apppb.ProviderLimits{Provider: id}
	b, ok, err := tx.Get(limits, id)
	if err != nil {
		return limitsOutcome{}, err
	}
	if ok {
		if err := proto.Unmarshal(b, row); err != nil {
			return limitsOutcome{}, err
		}
	}
	seen := map[string]bool{}
	now := time.Now().UnixMilli()
	fresh := make([]*apppb.LimitWindow, 0, MaxLimitWindows)
	for _, w := range windows {
		seen[w.GetId()] = true
		w = proto.CloneOf(w)
		w.ObservedAtMs, w.Agent = now, agent
		fresh = append(fresh, w)
	}
	for _, w := range row.GetWindows() {
		// A window that has reset since it was seen no longer holds, and
		// an agent may never report it again.
		if !seen[w.GetId()] && !windowReset(w, now) {
			fresh = append(fresh, w)
		}
	}
	slices.SortStableFunc(fresh, func(a, b *apppb.LimitWindow) int {
		if a.GetObservedAtMs() > b.GetObservedAtMs() {
			return -1
		}
		if a.GetObservedAtMs() < b.GetObservedAtMs() {
			return 1
		}
		return 0
	})
	row.EventAtMs = now
	if dropped {
		row.DroppedAtMs = now
	}
	if len(windows) > 0 {
		row.RefreshFailedAtMs = 0
	}
	row.Windows = fresh[:min(len(fresh), MaxLimitWindows)]
	b, err = proto.Marshal(row)
	if err != nil {
		return limitsOutcome{}, err
	}
	return limitsOutcome{plan: id}, tx.Put(limits, id, b)
}

// bridgeLimits keeps what agent, answering a bridge here with p, saw of
// its plan: this Node's to show, as its own turns' are.
func (a *App) bridgeLimits(agent string, p *Provider) func(context.Context, []*apppb.LimitWindow) error {
	var version string
	if p == nil {
		b, _, err := a.srv.Get(context.Background(), sharePrivate, homePlanVersion+agent)
		if err != nil {
			return nil
		}
		version = string(b.Data)
	}
	return func(ctx context.Context, windows []*apppb.LimitWindow) error {
		kept, dropped := usableLimits("agent", agent, windows)
		var got limitsOutcome
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			var err error
			got, err = observeLimitsEvent(tx, agent, p, version, kept, dropped)
			return err
		})
		logLimitsEvent("bridge", providerID(p), agent, len(kept), dropped, got, err)
		return err
	}
}

// pruneLimits drops, as the Node starts, the kept windows that have reset
// since they were seen: what was used in them no longer holds, and the
// next turn on the plan reports the new window.
func (a *App) pruneLimits(ctx context.Context) error {
	var rows []*apppb.ProviderLimits
	if err := a.eachEntity(ctx, limits, func(b []byte) {
		row := &apppb.ProviderLimits{}
		if proto.Unmarshal(b, row) == nil && row.GetProvider() != "" {
			rows = append(rows, row)
		}
	}); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, row := range rows {
			kept := slices.DeleteFunc(slices.Clone(row.GetWindows()), func(w *apppb.LimitWindow) bool {
				return windowReset(w, now)
			})
			if len(kept) == len(row.GetWindows()) {
				continue
			}
			if len(kept) == 0 {
				if err := tx.Delete(limits, row.GetProvider()); err != nil {
					return err
				}
				continue
			}
			row.Windows = kept
			b, err := proto.Marshal(row)
			if err != nil {
				return err
			}
			if err := tx.Put(limits, row.GetProvider(), b); err != nil {
				return err
			}
		}
		return nil
	})
}

// windowReset says whether w has reset by now, in Unix milliseconds.
func windowReset(w *apppb.LimitWindow, now int64) bool {
	return w.GetResetsAtMs() > 0 && w.GetResetsAtMs() <= now
}

// currentPlanID names the plan agent's observation through p belongs to,
// or, when it is none now, says why.
func currentPlanID(tx state.Tx, agent string, p *Provider, version string) (id, skipped string, _ error) {
	if p == nil {
		if ok, err := currentHomePlan(tx, agent, version); err != nil || !ok {
			return "", "sign-in replaced or signed out", err
		}
		return "home:" + agent, "", nil
	}
	if isLocalAgentAccount(p.Kind) {
		current, err := loadProvider(tx, p.ID)
		if isNotFound(err) {
			return "", "account removed", nil
		}
		if err != nil {
			return "", "", err
		}
		if !isLocalAgentAccount(current.GetKind()) || current.GetAgent() != agent || current.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT || current.GetKeyVersion() != version {
			return "", "account replaced or signed out", nil
		}
		return p.ID, "", nil
	}
	if p.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
		return "", "not an account", nil
	}
	// A late turn cannot repopulate a removed or rekeyed account.
	current, err := loadProvider(tx, p.ID)
	if isNotFound(err) {
		return "", "account removed", nil
	}
	if err != nil {
		return "", "", err
	}
	if current.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT || p.SecretFile != "" && filepath.Base(p.SecretFile) != providerKeyName(current) {
		return "", "account replaced", nil
	}
	return p.ID, "", nil
}
