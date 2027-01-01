package app

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The turn record already stores the selected member. Keep one local
// marker per active pool session even if the binding changes mid-turn.
const poolRunKey = "pool-run/"

func markPoolTurn(tx state.Tx, session, turn string, provider *Provider) error {
	return tx.Put(sharePrivate, poolRunKey+session, []byte(turn+"/"+poolDestination(provider)))
}

func activePoolTurn(tx state.Tx, session, turn string) (string, bool, error) {
	b, ok, err := tx.Get(sharePrivate, poolRunKey+session)
	if err != nil || !ok {
		return "", false, err
	}
	id, destination, valid := strings.Cut(string(b), "/")
	if !valid || id != turn {
		return "", false, errors.New("invalid active pool turn")
	}
	return destination, true, nil
}

const poolRecoveryPaused = "Pool paused after restart, previous execution uncertain, input not replayed"

// Only explicit adapter rejection or a local pre-dispatch decision qualifies.
// A status code, diagnostic text, disconnect or silence cannot establish it.
var (
	ErrBeforeNoBalance = errors.New("rejected before execution: no balance")
	ErrBeforeRevoked   = errors.New("rejected before execution: credential revoked")
	ErrBeforeLimited   = errors.New("rejected before execution: rate limited")
)

type poolAttempt struct {
	binding poolBinding
	pool    providerPool
	tried   map[string]bool
	until   time.Time
}

func (t *turn) notePoolAttempt(result string) {
	member := providerID(t.ref.Provider)
	if member == "" {
		member = "own"
	}
	slog.Info("pool attempt", "attempt", t.ref.Turn+"/"+member, "member", member, "revision", t.pool.pool.Revision, "result", result)
}

func (a *App) startPool(tx state.Tx, s *apppb.Session, use apppb.AgentUse) (*poolAttempt, error) {
	db, err := readPools(tx)
	if err != nil {
		return nil, err
	}
	b, ok := db.Sessions[s.GetId()]
	if !ok {
		return nil, nil
	}
	p := db.Pools[b.Pool]
	if b.Revision == 0 || p.Agent != s.GetAgent() || s.GetRouter() != "" || s.GetElsewhere() != nil || s.GetNativeTerminal() {
		return nil, invalid("pool binding no longer matches session")
	}
	attempt := &poolAttempt{b, p, make(map[string]bool), time.Now().Add(30 * time.Second)}
	return attempt, a.selectMember(tx, s, use, attempt)
}

func (a *App) selectMember(tx state.Tx, s *apppb.Session, use apppb.AgentUse, p *poolAttempt) error {
	members, err := a.poolMembers(tx, p.pool)
	if err != nil {
		return err
	}
	best := -1.0
	selected := ""
	for _, m := range members {
		if p.tried[m.ID] || m.Status != "unknown" {
			continue
		}
		if m.ID != "own" && m.destination != p.binding.Destination {
			continue
		}
		if !slices.ContainsFunc(m.Models, func(model *apppb.Model) bool {
			return model.GetId() == p.binding.Model && (s.GetEffort() == "" || slices.ContainsFunc(model.GetEfforts(), func(e *apppb.Effort) bool { return e.Id == s.GetEffort() }))
		}) {
			continue
		}
		if m.ID == "own" {
			if use != apppb.AgentUse_AGENT_USE_PERSON && !onOwnAccount(s) {
				continue
			}
			if err := mayUse(tx, s.GetAgent(), use); err != nil {
				var rejection *state.Rejection
				if errors.As(err, &rejection) {
					continue
				}
				return err
			}
		}
		score := 0.0
		if m.Remaining != nil {
			score = *m.Remaining
		}
		if score > best {
			best, selected = score, m.ID
		}
		if p.pool.Policy == "ordered" {
			break
		}
	}
	if selected == "" {
		return invalid("no eligible pool member for " + p.binding.Model + " at this effort, check providers status")
	}
	p.tried[selected] = true
	if selected == "own" {
		selected = ""
	}
	if s.Provider != selected || s.Model != p.binding.Model {
		resetCompactModel(s)
	}
	s.Provider, s.Model, s.CustomModel = selected, p.binding.Model, false
	return nil
}

func (t *turn) checkPoolPolicy(tx state.Tx, s *apppb.Session) error {
	db, err := readPools(tx)
	if err != nil {
		return err
	}
	p := t.pool
	changed := db.Sessions[s.GetId()] != p.binding || db.Pools[p.binding.Pool].Revision != p.pool.Revision
	if changed || s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING || s.GetProvider() != providerID(t.ref.Provider) || s.GetModel() != t.ref.Model || s.GetEffort() != t.ref.Effort || s.GetRouter() != "" || s.GetElsewhere() != nil || s.GetNativeTerminal() {
		return errors.New("session or policy changed, paused")
	}
	return nil
}

// Keep steering closed across the store commit and the in-memory switch.
// Only admission to the new attempt reopens it.
func (a *App) nextMember(id string, t *turn) (func(), error) {
	a.mu.Lock()
	t.steeringClosed = true
	a.mu.Unlock()
	if t.submitted.Load() {
		return nil, errors.New("pool retry blocked by activity")
	}
	p := t.pool
	var apply func()
	err := a.srv.Update(t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if err := t.checkPoolPolicy(tx, s); err != nil {
			return err
		}
		if err := a.selectMember(tx, s, t.use, p); err != nil {
			return err
		}
		provider, gone, err := a.provider(tx, s)
		if err != nil {
			return err
		}
		if gone || t.ctx.Err() != nil || t.submitted.Load() || !time.Now().Before(p.until) {
			return errors.New("pool retry cancelled, unavailable or expired")
		}
		version, _, err := tx.Get(sharePrivate, homePlanVersion+s.GetAgent())
		if err != nil {
			return err
		}
		via, err := viaOf(tx, s)
		if err != nil {
			return err
		}
		record := proto.CloneOf(t.record)
		next := SessionRef{ID: id, Provider: provider, Model: s.Model}
		if _, ok := as[IdleCompactor](t.agent); ok {
			n, err := threshold(tx, s, compactModel(s))
			if err != nil {
				return err
			}
			record.CompactThreshold = proto.Int64(compactLaunch(s, &next, n, t.ref.IdleCompact))
		}
		record.Provider = proto.String(s.GetProvider())
		record.Model = proto.String(s.GetModel())
		record.Effort = proto.String(s.GetEffort())
		record.Via = via
		record.Priced = nil
		// The next member's execution gives its own.
		record.Receipt = ""
		price, err := priceThrough(tx, provider)
		if err != nil {
			return err
		}
		price.record(record)
		if err := saveTurn(tx, id, record); err != nil {
			return err
		}
		if err := markPoolTurn(tx, id, record.GetId(), provider); err != nil {
			return err
		}
		if err := saveSession(tx, s); err != nil {
			return err
		}
		apply = func() {
			if s.CompactWindow == 0 {
				resolveCompactLaunch(t.ctx, t.agent, &next)
			}
			a.mu.Lock()
			t.ref.Provider = provider
			t.ref.compactTarget = next.compactTarget
			t.ref.IdleCompact = next.IdleCompact
			t.ref.IdleCompactThreshold = next.IdleCompactThreshold
			t.record.CompactThreshold = record.CompactThreshold
			t.homeVersion = string(version)
			t.record.Provider = record.Provider
			t.record.Model = record.Model
			t.record.Effort = record.Effort
			t.record.Via = record.Via
			t.record.Priced = record.Priced
			t.record.Receipt = ""
			a.mu.Unlock()
		}
		return nil
	})
	return apply, err
}

// RejectedBeforeExecution recognizes only the three typed admission failures.
func RejectedBeforeExecution(err error) bool {
	return errors.Is(err, ErrBeforeNoBalance) || errors.Is(err, ErrBeforeRevoked) || errors.Is(err, ErrBeforeLimited)
}
