package app

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// MaxLimitWindows bounds both an observation and a provider's stored windows.
const MaxLimitWindows = 8

// ValidLimitWindow checks an agent observation before it enters the store.
func ValidLimitWindow(w *apppb.LimitWindow) bool {
	return w != nil && w.GetId() != "" && len(w.GetId()) <= 128 && printable(w.GetId()) &&
		w.GetLabel() != "" && len(w.GetLabel()) <= 128 && printable(w.GetLabel()) &&
		w.GetKind() >= apppb.LimitKind_LIMIT_KIND_FIVE_HOUR && w.GetKind() <= apppb.LimitKind_LIMIT_KIND_OTHER &&
		w.GetStatus() >= apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED && w.GetStatus() <= apppb.LimitStatus_LIMIT_STATUS_REACHED &&
		w.GetResetsAtMs() >= 0 && (w.UsedFraction == nil || !math.IsNaN(w.GetUsedFraction()) && !math.IsInf(w.GetUsedFraction(), 0) && w.GetUsedFraction() >= 0)
}

func (o *output) Limits(windows []*apppb.LimitWindow) error {
	if len(windows) == 0 || len(windows) > MaxLimitWindows {
		return nil
	}
	seen := map[string]bool{}
	for _, w := range windows {
		if !ValidLimitWindow(w) || seen[w.GetId()] {
			return nil
		}
		seen[w.GetId()] = true
	}
	return o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		id := "home:" + s.GetAgent()
		if p := o.t.ref.Provider; p != nil {
			if p.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
				return nil
			}
			// A turn finishing after its provider was removed cannot recreate its row.
			current, err := loadProvider(tx, p.ID)
			if isNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if current.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
				return nil
			}
			id = p.ID
		}
		row := &apppb.ProviderLimits{Provider: id}
		b, ok, err := tx.Get(limits, id)
		if err != nil {
			return err
		}
		if ok {
			if err := proto.Unmarshal(b, row); err != nil {
				return err
			}
		}
		now := time.Now().UnixMilli()
		fresh := make([]*apppb.LimitWindow, 0, MaxLimitWindows)
		for _, w := range windows {
			w = proto.CloneOf(w)
			w.ObservedAtMs, w.Agent = now, s.GetAgent()
			fresh = append(fresh, w)
		}
		for _, w := range row.GetWindows() {
			if !seen[w.GetId()] {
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
		row.Windows = fresh[:min(len(fresh), MaxLimitWindows)]
		b, err = proto.Marshal(row)
		if err != nil {
			return err
		}
		return tx.Put(limits, id, b)
	})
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
				return w.GetResetsAtMs() > 0 && w.GetResetsAtMs() <= now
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
			b, err := proto.Marshal(&apppb.ProviderLimits{Provider: row.GetProvider(), Windows: kept})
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
