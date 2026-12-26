package app

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

func loadExitUsage(tx state.Tx, id string) (*apppb.ExitStatus, error) {
	b, ok, err := tx.Get(sharePrivate, "exit-usage/"+id)
	out := &apppb.ExitStatus{Id: id}
	if err != nil || !ok {
		return out, err
	}
	return out, proto.Unmarshal(b, out)
}

func (a *App) recordExitUsage(id string, usage *apppb.BridgeUsage) {
	if usage == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	err := a.update(ctx, func(tx state.Tx) error {
		row, err := loadExitUsage(tx, id)
		if err != nil {
			return err
		}
		if row.Turns < math.MaxUint64 {
			row.Turns++
		}
		row.InputTokens = saturatedTokens(row.InputTokens, usage.Input)
		row.OutputTokens = saturatedTokens(row.OutputTokens, usage.Output)
		row.Cache = addCacheSlot(row.Cache, time.Now(), usage)
		return putMessage(tx, sharePrivate, "exit-usage/"+id, row)
	})
	if err != nil {
		slog.Error("recording Exit usage failed")
	}
}

// Only a host-authenticated ended-share response or the signed expiry is
// ended-grant evidence. Connection failures leave it alone; a later successful
// probe restores a grant whose host had temporarily turned Exits off.
func (a *App) recordExitGrantState(ctx context.Context, e *apppb.Exit, probeErr error) {
	stateName := ""
	token, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.UnixMilli(e.ChangedMs), Domain)
	if err == nil && !token.Expires.IsZero() && !token.Expires.After(time.Now()) {
		stateName = "expired"
	} else if errors.Is(probeErr, keywire.ErrShareEnded) {
		stateName = "revoked"
	} else if probeErr == nil {
		stateName = "reachable"
	}
	if stateName == "" {
		return
	}
	if err := a.update(ctx, func(tx state.Tx) error {
		row, err := loadExitUsage(tx, e.Id)
		if err != nil {
			return err
		}
		if stateName == "reachable" && row.Reachability != "revoked" {
			return nil
		}
		row.Reachability = stateName
		row.CheckedMs = time.Now().UnixMilli()
		return putMessage(tx, sharePrivate, "exit-usage/"+e.Id, row)
	}); err != nil {
		slog.Error("recording Exit grant state failed")
	}
}

func (a *App) exitStatuses(ctx context.Context) ([]byte, error) {
	rows, err := a.exitRows(ctx)
	if err != nil {
		return nil, err
	}
	out := &apppb.ExitStatuses{}
	for _, r := range rows {
		out.Exits = append(out.Exits, r.status)
	}
	return proto.Marshal(out)
}

// exitRow is one of the Network's Exits, not removed, with its status.
type exitRow struct {
	exit   *apppb.Exit
	status *apppb.ExitStatus
}

func (a *App) exitRows(ctx context.Context) ([]exitRow, error) {
	var out []exitRow
	err := a.update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, exits)
		if err != nil {
			return err
		}
		for _, id := range list {
			e, err := loadExit(tx, id)
			if err != nil {
				return err
			}
			if e.Removed {
				continue
			}
			row, err := loadExitUsage(tx, id)
			if err != nil {
				return err
			}
			if token, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.UnixMilli(e.ChangedMs), Domain); err == nil {
				row.ExpiresMs = exit.NoExpiry
				if !token.Expires.IsZero() {
					row.ExpiresMs = token.Expires.UnixMilli()
				}
			}
			if row.Reachability == "revoked" || row.Reachability == "expired" {
				out = append(out, exitRow{e, row})
				continue
			}
			rec, err := loadExitOffer(tx, id)
			if err != nil {
				return err
			}
			entry := a.exitEntry(id)
			fetched := time.UnixMilli(rec.GetFetchedMs())
			switch {
			case rec.GetEngines() != nil && time.Since(fetched) < exitDiscoveryTTL && fetched.After(entry.invalid):
				row.Reachability, row.CheckedMs, row.Via = "reachable", rec.FetchedMs, entry.via
				row.PlaintextFallback = slices.ContainsFunc(rec.Engines.GetEngines(), (*apppb.Engine).GetPlaintextFallback)
			case !entry.invalid.IsZero() || rec.GetTriedMs() > 0:
				row.Reachability, row.CheckedMs = "unreachable", max(entry.invalid.UnixMilli(), rec.GetTriedMs())
			default:
				row.Reachability = "unknown"
			}
			out = append(out, exitRow{e, row})
		}
		return nil
	})
	return out, err
}

func saturatedTokens(total, used int64) int64 {
	used = max(0, used)
	return total + min(used, math.MaxInt64-total)
}
