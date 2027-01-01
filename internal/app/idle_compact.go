package app

import (
	"bytes"
	"context"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Grants can themselves write state. Never look them up inside a store transaction.
func (a *App) activeCompactPolicy(ctx context.Context) *autocompact.Policy {
	p, err := a.pluginsLoaded()
	if err != nil || p.compact == nil {
		return nil
	}
	in, err := p.grants.Enabled(ctx, p.compact.Manifest.ID)
	if err != nil || !p.hosted(in) {
		return nil
	}
	return p.compact
}

// Use the selected provider even on its first turn, before there is
// a measurement in the session. Only managed launches carry a target.
func compactLaunch(s *apppb.Session, r *SessionRef, n autocompact.Target, enabled bool) int64 {
	if p := r.Provider; p != nil && p.ContextWindow > 0 {
		s.CompactWindow = p.ContextWindow
	}
	limit := n.Limit(s.CompactWindow)
	r.compactTarget = n
	r.IdleCompact = enabled
	r.IdleCompactThreshold = 0
	if r.IdleCompact {
		r.IdleCompactThreshold = limit
	}
	return limit
}

// Resolve a new model outside the store transaction. A percentage waits for
// a known capacity. Only fixed targets can launch without a window.
func resolveCompactLaunch(ctx context.Context, agent Agent, r *SessionRef) {
	if !r.IdleCompact || (r.compactTarget.Percent == 0 && !r.compactTarget.UseDefault) {
		return
	}
	var c compactReading
	c.resolveWindow(ctx, agent, *r)
	if c.window > 0 {
		r.IdleCompactThreshold = r.compactTarget.Limit(c.window)
	}
}

func (a *App) prepareCompaction(tx state.Tx, s *apppb.Session, t *turn, q *apppb.QueuedMessage, enabled bool) error {
	_, supported := as[IdleCompactor](t.agent)
	if !supported && !t.record.Compaction {
		return nil
	}
	n, err := threshold(tx, s, compactModel(s))
	if err != nil {
		return err
	}
	if supported {
		t.record.CompactThreshold = proto.Int64(compactLaunch(s, &t.ref, n, enabled))
	}
	if q.CompactThreshold != nil {
		t.record.CompactThreshold = q.CompactThreshold
		t.record.BeforeTokens = q.CompactContext
	}
	return nil
}

type compactReading struct {
	tokens    int64
	model     string
	window    int64
	records   []*apppb.CompactRecord
	compacted bool
}

func (c *compactReading) boundary(u Usage) {
	b := u.Boundary
	source := "agent_native"
	if b.Trigger == "manual" {
		source = "manual"
	}
	e := &apppb.CompactRecord{Source: source, Outcome: "completed", BeforeTokens: b.BeforeTokens, AfterTokens: b.AfterTokens}
	if !u.At.IsZero() {
		e.AtMs = u.At.UnixMilli()
	}
	c.records = appendRecent(c.records, e)
	c.compacted = true
}

// Only the appended bytes belong to this turn. In particular a boundary
// at EOF belongs here even if there is no following summary item.
func (c *compactReading) measure(ctx context.Context, agent IdleCompactor, t *turn, epoch []byte, segment LineRange) {
	r := t.record
	if r.CompactStartByte == nil || (!bytes.Equal(r.Epoch, epoch) && r.GetCompactStartByte() != 0) {
		return
	}
	segment.From = r.GetCompactStartByte()
	if segment.From >= segment.To {
		return
	}
	// On its first turn a fork or rewind may copy old history into
	// the growing file. Only timestamped events of this turn count.
	copied := segment.From == 0 && t.ref.ForkFrom != ""
	read := segment.From
	err := streamRange(ctx, agent, segment, false, CompactionMeter(agent), func(lines []LineRead) error {
		for _, line := range lines {
			read += line.Size
			for _, u := range line.Used {
				if u.Subagent || (copied && u.At.UnixMilli() < r.StartedMs) {
					continue
				}
				switch {
				case u.Boundary != nil:
					c.boundary(u)
				case u.Compacted:
					c.compacted = true
				default:
					c.model, c.window = u.Model, u.Window
					c.tokens = u.Context
					if u.Context == 0 {
						c.tokens = u.Tokens.Prompt() + u.Tokens.Output
					}
				}
			}
		}
		return nil
	})
	if err != nil || read != segment.To {
		c.tokens = 0
	}
}

func (c *compactReading) resolveWindow(ctx context.Context, agent Agent, r SessionRef) {
	if r.Provider != nil && r.Provider.ContextWindow > 0 {
		c.window = r.Provider.ContextWindow
		return
	}
	if resolver, ok := as[ContextWindowResolver](agent); ok {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		w, err := resolver.ContextWindows(ctx, []*apppb.PluginContextWindow{{SessionId: r.ID, Provider: providerID(r.Provider), Model: r.Model, ReportedModel: c.model, ReportedWindow: c.window}})
		if err == nil && len(w) == 1 && w[0] > 0 && w[0] <= maxExitWindow {
			c.window = w[0]
		}
	}
}

// The automatic command keeps the threshold that triggered it. Other
// records use the latest policy and the window observed on this turn.
func (c compactReading) finishPolicy(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	window := c.window
	model := r.GetModel()
	if model == "" && validModel(c.model) {
		model = c.model
	}
	if s.Provider == r.GetProvider() && s.Model == r.GetModel() {
		if s.Model == "" && model != "" && model != s.CompactModel {
			if s.CompactModel != "" {
				resetCompactModel(s)
			}
			s.CompactModel = model
		}
		model = compactModel(s)
		if window > 0 {
			s.CompactWindow = window
		} else {
			window = s.CompactWindow
		}
	}
	if r.TriggerSource != apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD {
		n, err := threshold(tx, s, model)
		if err != nil {
			return err
		}
		r.CompactThreshold = proto.Int64(n.Limit(window))
	}
	return nil
}

// The queue has already had its turn. Claim the empty slot or leave the
// decision to a later measurement. No detached timer or startup rescan.
func (a *App) idleCompact(tx state.Tx, s *apppb.Session, t *turn, c compactReading, policy *autocompact.Policy) error {
	if s.Provider != t.record.GetProvider() || s.Model != t.record.GetModel() {
		return nil
	}
	limit := t.record.GetCompactThreshold()
	tokens := c.tokens
	attempt, blocked := policy.OnTurnEnd(tokens, limit, s.CompactBlocked, c.compacted || t.record.Compaction)
	s.CompactBlocked = blocked
	if !attempt || s.State != apppb.SessionState_SESSION_STATE_IDLE || s.Native == "" || s.Unlisted || s.Removed || s.Retry != nil || s.Elsewhere != nil || s.NativeTerminal || s.PromptFlow {
		return nil
	}
	if len(s.Background) > 0 || anyRunning(s.Subagents) || a.stopPending(s.Id) || t.record.Guest != nil {
		return nil
	}
	if s.Provider != "" && a.providerSigningIn(s.Provider) {
		return nil
	}
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return err
	}
	if q.starting() != nil || len(q.index.Order) > 0 || q.index.Paused || q.index.WaitingForSlot || q.index.WaitingForEarlierWork || len(q.index.Steering) > 0 {
		return nil
	}
	cmd := &apppb.CompactSession{SessionId: s.Id, Priority: "normal"}
	m := &apppb.QueuedMessage{TriggerSource: apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD, Priority: cmd.Priority,
		CompactThreshold: &limit, CompactContext: &tokens, Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: cmd}}}
	if a.mayRun(tx, s, useOf(m)) != nil || a.admitSession(tx, s) != nil {
		return nil
	}
	q.withSession = true
	if err := q.add(m, true, false, a.queueRoom()); err != nil {
		return err
	}
	s.CompactBlocked = true
	a.started(s)
	return nil
}
