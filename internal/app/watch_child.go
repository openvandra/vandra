package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type childConsent struct {
	Name     string            `json:"name"`
	Child    *scheduledChild   `json:"child"`
	Timer    *apppb.WatchTimer `json:"timer"`
	MaxFires int               `json:"max_fires"`
	Expires  string            `json:"expires_at"`
}

// Bind the approval to the effective launch settings, including the
// directory and provider. Never follow a parent into another project.
type scheduledChild struct {
	Route            string               `json:"route,omitempty"`
	ExitPrivacy      string               `json:"exit_privacy,omitempty"`
	ClaudeAutoMemory string               `json:"claude_auto_memory,omitempty"`
	Agent            string               `json:"agent"`
	Cwd              string               `json:"cwd"`
	Provider         string               `json:"provider,omitempty"`
	Model            string               `json:"model,omitempty"`
	Effort           string               `json:"effort,omitempty"`
	Permission       string               `json:"permission"`
	Limit            apppb.PermissionRisk `json:"risk"`
}

func (a *App) checkScheduledChild(tx state.Tx, s *apppb.Session, child *scheduledChild) (starter, error) {
	c, err := a.starterOf(s)
	if err != nil {
		return c, err
	}
	if s.Removed || realDir(s.Cwd) != s.Cwd {
		return c, invalid("the scheduled directory is unavailable or has changed")
	}
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_AGENT); err != nil {
		return c, err
	}
	level := s.Permission
	if level == dangerous {
		level = startLevel(a.agent(s.Agent), c.limit)
	}
	current := scheduledChild{Agent: s.Agent, Cwd: s.Cwd, Provider: s.Provider, Model: s.Model, Effort: s.Effort, Permission: level, Limit: c.limit, ExitPrivacy: s.ExitPrivacy, ClaudeAutoMemory: s.ClaudeAutoMemory}
	if s.Provider != "" {
		id, err := movedProvider(tx, s.Provider)
		if err != nil {
			return c, err
		}
		p, err := loadProvider(tx, id)
		if err != nil {
			return c, err
		}
		// Do not put the provider's URL, key hint or credentials in the approval.
		route := &apppb.Provider{Id: id, Kind: p.Kind, Target: p.Target, Node: p.Node, Engine: p.Engine, EngineProvider: p.EngineProvider, ExitId: p.ExitId, UpdatedMs: p.UpdatedMs}
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(route)
		if err != nil {
			return c, err
		}
		current.Route = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	if child.Agent != "" && *child != current {
		return c, invalid("the session's launch settings changed")
	}
	*child = current
	return c, nil
}

// The new session, its first turn and the next due time commit together.
// While the previous run is busy, skip ticks without spending a fire.
func (a *App) scanScheduledChild(tx state.Tx, s *apppb.Session, w *sessionWatch, now time.Time) (bool, error) {
	if now.After(w.Expires) {
		return false, a.cancelWatch(tx, s, w.ID)
	}
	next := w.nextTimer(now)
	last := next.IsZero() || next.After(w.Expires)
	if w.LastSession != "" {
		previous, err := loadSession(tx, w.LastSession)
		if err != nil && !isNotFound(err) {
			return false, err
		}
		busy := false
		if err == nil {
			q, err := loadQueue(tx, previous.Id)
			if err != nil {
				return false, err
			}
			busy = previous.State != apppb.SessionState_SESSION_STATE_IDLE || previous.Retry != nil || q.starting() != nil || len(q.index.Order) > 0
		}
		if busy {
			if last {
				return false, a.cancelWatch(tx, s, w.ID)
			}
			w.Last, w.Next, w.LastResult = now, next, "skipped"
			return true, saveWatch(tx, s, w)
		}
	}
	id := uri.NewID().String()
	if err := a.startScheduledChild(tx, s, w, id); err != nil {
		if admissionFull(err) {
			w.Next = now.Add(time.Second)
			return true, saveWatch(tx, s, w)
		}
		var rejected *state.Rejection
		if errors.As(err, &rejected) {
			return false, a.cancelWatch(tx, s, w.ID)
		}
		return false, err
	}
	child, err := loadSession(tx, id)
	if err != nil {
		return false, err
	}
	w.Fires++
	w.End = last || w.Fires >= w.MaxFires
	w.Last, w.Next, w.LastResult, w.LastSession = now, next, "matched", id
	m := &apppb.QueuedMessage{
		Text:  watchText(w, w.Prompt, now, time.Time{}),
		Watch: &apppb.WatchWake{Id: w.ID, Name: w.Name, Reason: w.LastResult, Output: w.Prompt},
	}
	if _, err := a.submit(tx, child, m, false); err != nil {
		return false, err
	}
	if err := saveSession(tx, child); err != nil {
		return false, err
	}
	if w.End {
		return false, a.cancelWatch(tx, s, w.ID)
	}
	return true, saveWatch(tx, s, w)
}

func (a *App) startScheduledChild(tx state.Tx, s *apppb.Session, w *sessionWatch, id string) error {
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_SCHEDULED); err != nil {
		return err
	}
	c, err := a.checkScheduledChild(tx, s, w.Child)
	if err != nil {
		return err
	}
	var memory *string
	if s.ClaudeAutoMemory != "" {
		memory = &s.ClaudeAutoMemory
	}
	return a.startFor(tx, c, id, startArgs{ClaudeAutoMemory: memory, Title: w.Name, Prompt: w.Prompt, Agent: c.agent, Cwd: c.cwd,
		Provider: c.provider, Model: c.model, Effort: c.effort, Permission: w.Child.Permission})
}
