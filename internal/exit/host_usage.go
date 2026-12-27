package exit

import (
	"context"
	"encoding/hex"
	"log/slog"
	"math"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func (h *Host) Begin(ctx context.Context, p keywire.Peer, o *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, err := h.check(p, o)
	if err != nil {
		return nil, nil, err
	}
	if h.draining || h.stopped {
		// Busy, not refused: the borrower tries again, and finds the
		// restarted Exit.
		return nil, nil, Restarting()
	}
	id := hex.EncodeToString(r.Grant.Id)
	turns := h.turns[id]
	total := 0
	for _, live := range h.turns {
		total += len(live)
	}
	if len(turns) >= 64 || total >= 256 {
		return nil, nil, keywire.ErrBusy
	}
	old := r.Grant.Turns
	if old < math.MaxUint64 {
		r.Grant.Turns++
	}
	if err = h.file.save(h.records); err != nil {
		r.Grant.Turns = old
		return nil, nil, err
	}
	var cancel context.CancelFunc
	if end := GrantEnd(r.Grant); end.IsZero() {
		ctx, cancel = context.WithCancel(ctx)
	} else {
		ctx, cancel = context.WithDeadline(ctx, end)
	}
	turn := &hostTurn{cancel}
	if turns == nil {
		turns = map[*hostTurn]struct{}{}
		h.turns[id] = turns
	}
	turns[turn] = struct{}{}
	h.runs.Add(1)
	return ctx, func(usage *apppb.BridgeUsage) {
		defer h.runs.Done()
		cancel()
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(turns, turn)
		if len(turns) == 0 {
			delete(h.turns, id)
		}
		if usage != nil {
			input, output, written := r.Grant.InputTokens, r.Grant.OutputTokens, r.Grant.CacheWriteTokens
			r.Grant.InputTokens = saturate(r.Grant.InputTokens, usage.Input)
			r.Grant.OutputTokens = saturate(r.Grant.OutputTokens, usage.Output)
			r.Grant.CacheWriteTokens = saturate(r.Grant.CacheWriteTokens, usage.CacheWrite)
			if err := h.file.save(h.records); err != nil {
				r.Grant.InputTokens, r.Grant.OutputTokens, r.Grant.CacheWriteTokens = input, output, written
				slog.Error("recording Exit grant usage failed")
			}
		}
	}, nil
}
func saturate(total, used int64) int64 { return total + min(max(0, used), math.MaxInt64-total) }

// StopTurns permanently stops admission and waits for the last usage writes.
// Closing the transport alone leaves runs alive for reconnecting borrowers.
func (h *Host) StopTurns() {
	h.mu.Lock()
	h.stopped = true
	for _, live := range h.turns {
		for turn := range live {
			turn.cancel()
		}
	}
	h.mu.Unlock()
	// Begin registers under mu. Finishing needs the same lock to save usage.
	h.runs.Wait()
}

// Drain refuses new runs from now, as busy, and says how many are still
// running; Resume takes runs again.
func (h *Host) Drain() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.draining = true
	total := 0
	for _, live := range h.turns {
		total += len(live)
	}
	return total
}

func (h *Host) Resume() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.draining = false
}

// Restarting is the refusal of a run while the Exit restarts for an
// update: busy, which a borrower tries again.
func Restarting() error {
	return &state.Rejection{Code: "busy", Message: "this Exit is restarting for an update; try again shortly"}
}
