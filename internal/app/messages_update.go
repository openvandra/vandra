package app

import (
	"context"
	"encoding/json"
	"errors"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// updated is what session_update says: where the session now stands.
type updated struct {
	Parent           string `json:"parent"`
	ClaudeAutoMemory string `json:"claude_auto_memory,omitempty"`
	Session          string `json:"session"`
	Title            string `json:"title"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
	Effort           string `json:"effort,omitempty"`
	Permission       string `json:"permission"`
}

// updateArgs is what session_update is given; a field left out keeps
// its value, and an empty provider, model or effort is the agent's own.
type updateArgs struct {
	ClaudeAutoMemory                           *string `json:"claude_auto_memory,omitempty"`
	Session                                    string  `json:",omitempty"`
	Title, Provider, Model, Effort, Permission *string `json:",omitempty"`
	Parent                                     *string `json:",omitempty"`
}

func (a *App) updateTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.UpdateSession
	if err := toolRequest("session_update", args, &q); err != nil {
		return "", err
	}
	if q.CompactPriority != nil {
		return "", errors.New("a session's agent cannot change compactPriority")
	}
	if q.Router != nil || q.PermissionRevision != nil {
		return "", errors.New("a session's agent changes no router and passes no permission_revision")
	}
	in := updateArgs{Parent: q.Parent, Session: q.GetSessionId(), Title: q.Title, Provider: q.Provider, Model: q.Model, Effort: q.Effort, ClaudeAutoMemory: q.ClaudeAutoMemory, Permission: q.Permission}
	c, err := a.callerOf(ctx, session)
	if err != nil {
		return "", err
	}
	target, here, err := a.sessionOn(c.uri)
	if in.Session != "" {
		target, here, err = a.sessionOn(in.Session)
	}
	if err != nil {
		return "", err
	}
	return a.withConsent(ctx, ask, c, "session_update", target, "change", changeSummary(in), in, func(c starter) (string, error) {
		if !here {
			return a.actOn(ctx, keywire.NodeID(target.Node), c, "session_update", in)
		}
		out, err := a.updateSession(ctx, c, target.Session.String(), in)
		if err != nil {
			return "", err
		}
		return result(out)
	})
}

// updateSession changes session id of this Node for c, and says where it
// now stands.
func (a *App) updateSession(ctx context.Context, c starter, id string, in updateArgs) (updated, error) {
	if in.Provider != nil {
		if err := a.namedProvider(ctx, in.Provider); err != nil {
			return updated{}, err
		}
	}
	var out updated
	err := a.updateFrom(ctx, c.uri, func(tx state.Tx) error {
		s, err := a.updateFor(tx, c, id, in)
		if err != nil {
			return err
		}
		out = updated{Parent: s.Parent, Session: a.sessionURI(id), Title: s.GetTitle(), Provider: s.GetProvider(), Model: s.GetModel(), Effort: s.GetEffort(), ClaudeAutoMemory: listedMemory(s), Permission: s.GetPermission()}
		return nil
	})
	return out, err
}

// updateFor changes session id as c's agent asks: only itself or a
// session it started, never to a level riskier than c's own.
func (a *App) updateFor(tx state.Tx, c starter, id string, in updateArgs) (*apppb.Session, error) {
	s, err := loadSession(tx, id)
	if err != nil {
		return nil, err
	}
	if c.uri != a.sessionURI(id) && !a.mayActOn(tx, c, s) && (!in.onlyTitle() || !a.startedRemotely(tx, c, s)) {
		return nil, notStartedRefusal("changes only itself and those it started")
	}
	agent := a.agent(s.GetAgent())
	if agent == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if in.Title != nil {
		if err := a.renameSession(tx, id, *in.Title); err != nil {
			return nil, err
		}
		if s, err = loadSession(tx, id); err != nil {
			return nil, err
		}
	}
	if err := a.chooseClaudeMemory(s, in.ClaudeAutoMemory); err != nil {
		return nil, err
	}
	if in.Provider != nil || in.Model != nil || in.Effort != nil {
		provider, model, effort := s.GetProvider(), s.GetModel(), s.GetEffort()
		if in.Provider != nil {
			provider = *in.Provider
		}
		if in.Model != nil {
			model = *in.Model
		}
		if in.Effort != nil {
			effort = *in.Effort
		}
		if err := mayRunOwn(tx, s.GetAgent(), provider); err != nil {
			return nil, err
		}
		if err := a.chooseModel(tx, s, provider, model, effort); err != nil {
			return nil, err
		}
	}
	if in.Permission != nil && *in.Permission != s.GetPermission() {
		if *in.Permission == "" || !hasLevel(agent, *in.Permission) {
			return nil, noLevel(s.GetAgent(), agent, *in.Permission)
		}
		if risk(agent, *in.Permission) > c.limit {
			return nil, &state.Rejection{Code: "forbidden", Message: "a session sets no riskier a level than its own"}
		}
		if err := choosePermission(s, agent, *in.Permission); err != nil {
			return nil, err
		}
		a.touch(id)
	}
	if in.Parent != nil {
		if c.uri == a.sessionURI(id) && !c.approved && *in.Parent != s.Parent {
			return nil, notStartedRefusal("changes the parent only of sessions it started")
		}
		reaches := func(other *apppb.Session) bool {
			return c.uri == a.sessionURI(other.Id) || a.startedBy(tx, other, c.uri)
		}
		if c.approved {
			reaches = nil
		}
		if err := a.reparent(tx, s, *in.Parent, reaches); err != nil {
			return nil, err
		}
	}
	return s, saveSession(tx, s)
}
