package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) updateCmd(ctx context.Context, c state.Call) error {
	var m apppb.UpdateSession
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	t, _ := tokenFrom(ctx, c.Peer)
	var reaches func(*apppb.Session) bool
	if t != nil {
		reaches = func(s *apppb.Session) bool { return a.scopeReaches(t.GetScope(), s) }
	}
	return a.updateSessionCmd(c.Tx, c.Peer, &m, reaches)
}

// reparent validates the proposed edge against the final permission of s.
// The caller saves s in the same transaction as the descendant depths.
func (a *App) reparent(tx state.Tx, s *apppb.Session, parent string, reaches func(*apppb.Session) bool) error {
	old, err := a.parentOf(tx, s.Id)
	if err != nil {
		return err
	}
	var depth uint32
	var limit apppb.PermissionRisk
	denied := &state.Rejection{Code: "forbidden", Message: "changing parent requires control of the parent and the subtree"}
	if parent != "" {
		if s.NativeTerminal {
			return invalid("a native terminal session cannot have a parent")
		}
		p, here, err := a.sessionOn(parent)
		if err != nil {
			return err
		}
		if !here {
			return &state.Rejection{Code: "unsupported", Message: "parent must be a session on this Node"}
		}
		parent = p.String()
		owner, err := loadSession(tx, p.Session.String())
		if err != nil {
			return err
		}
		if reaches != nil && !reaches(owner) {
			return denied
		}
		if _, err := a.walkParents(tx, s.Id, parent, ""); err != nil {
			return err
		}
		pa := a.agent(owner.Agent)
		if pa == nil {
			return &state.Rejection{Code: "unavailable", Message: "parent agent is unavailable"}
		}
		if len(pa.Permissions()) > 0 {
			// Moving existing sessions grants no new permission level.
			// Compare the owner directly, without the cap on new starts.
			limit = risk(pa, owner.Permission)
			if err := a.checkTransferRisk(s, limit); err != nil {
				return err
			}
		}
		if !s.Unlisted {
			if err := a.childSlot(tx, parent, s.Id); err != nil {
				return err
			}
		}
		depth = childDepth(owner.Depth)
	}
	if parent == old {
		return nil
	}
	descendants, err := a.descendants(tx, s)
	if err != nil {
		return err
	}
	// descendants is breadth first, including unlisted intermediate sessions.
	depths := map[string]uint32{a.sessionURI(s.Id): depth}
	for _, child := range descendants {
		if reaches != nil && !reaches(child) {
			return denied
		}
		if limit != apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED {
			if err := a.checkTransferRisk(child, limit); err != nil {
				return err
			}
		}
		next := childDepth(depths[child.Parent])
		depths[a.sessionURI(child.Id)] = next
		if child.Depth != next {
			child.Depth = next
			if err := saveSession(tx, child); err != nil {
				return err
			}
		}
	}
	if err := a.writeParent(tx, s.Id, parent); err != nil {
		return err
	}
	a.children.move(s.Id, old, parent)
	s.Parent, s.Depth = parent, depth
	return nil
}

// An owner can manage the whole subtree, including a descendant whose
// permission the user raised after its creation.
func (a *App) checkTransferRisk(s *apppb.Session, limit apppb.PermissionRisk) error {
	agent := a.agent(s.Agent)
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "child agent is unavailable"}
	}
	if risk(agent, s.Permission) > limit {
		return &state.Rejection{Code: "forbidden", Message: "the subtree exceeds its new parent's permission"}
	}
	return nil
}
