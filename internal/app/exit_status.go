package app

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		row, err := loadExitUsage(tx, id)
		if err != nil {
			return err
		}
		if row.Turns < math.MaxUint64 {
			row.Turns++
		}
		row.InputTokens = saturatedTokens(row.InputTokens, usage.Input)
		row.OutputTokens = saturatedTokens(row.OutputTokens, usage.Output)
		return putMessage(tx, sharePrivate, "exit-usage/"+id, row)
	})
	if err != nil {
		slog.Error("recording Exit usage failed", "err", err)
	}
}

func (a *App) exitStatuses(ctx context.Context) ([]byte, error) {
	out := &apppb.ExitStatuses{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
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
			d := &a.exitDiscovery
			d.mu.Lock()
			entry := d.entries[id]
			d.mu.Unlock()
			row.Reachability = "unknown"
			if !entry.checked.IsZero() {
				row.CheckedMs = entry.checked.UnixMilli()
				row.Reachability = "unreachable"
			}
			if entry.verified && time.Since(entry.success) < exitDiscoveryTTL {
				row.Reachability = "reachable"
			}
			out.Exits = append(out.Exits, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}
