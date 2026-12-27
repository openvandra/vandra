package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func manageName(name string) bool {
	switch name {
	case "session.update", "session.compact":
		return true
	}
	return false
}

func (a *App) manageCommand(_ context.Context, c state.Call, name string, g *apppb.Grant, guest *apppb.Guest) error {
	var m proto.Message
	switch name {
	case "session.update":
		m = &apppb.UpdateSession{}
	case "session.compact":
		m = &apppb.CompactSession{}
	default:
		return forbidden()
	}
	if proto.Unmarshal(c.Payload, m) != nil {
		return invalid("malformed share command")
	}
	if u, ok := m.(*apppb.UpdateSession); ok {
		if u.Permission != nil && u.GetPermission() == dangerous {
			// Only this Network's own devices approve for the session.
			return forbidden()
		}
		if u.ClaudeAutoMemory != nil {
			// Auto memory is shared with other sessions in the host project.
			return forbidden()
		}
		if u.ExitPrivacy != nil || u.Parent != nil || u.Router != nil || u.CompactPriority != nil || u.CompactThreshold != nil {
			// Only this Network's own devices choose routers.
			return forbidden()
		}
	}
	forceSession(m, g.GetSession())
	switch v := m.(type) {
	case *apppb.UpdateSession:
		if a.isSwitching(g.GetSession()) {
			return &state.Rejection{Code: "busy", Message: "session is already switching accounts; retry in a moment"}
		}
		if v.Provider != nil {
			s, err := loadSession(c.Tx, g.GetSession())
			if err != nil {
				return err
			}
			if a.supportsAgentAccounts(s.GetAgent()) && *v.Provider != s.GetProvider() {
				// Only this Network's own devices switch local agent accounts.
				return forbidden()
			}
		}
		return a.updateSessionCmd(c.Tx, c.Peer, v, nil)
	case *apppb.CompactSession:
		return a.compactCall(c, v, &apppb.QueuedMessage{Guest: guest})
	default:
		return forbidden()
	}
}

func forceSession(m proto.Message, id string) {
	field := m.ProtoReflect().Descriptor().Fields().ByName("session_id")
	m.ProtoReflect().Set(field, protoreflect.ValueOfString(id))
}

func (a *App) guestManaged(tx state.Tx, g *apppb.Guest) (bool, error) {
	if g == nil {
		return false, nil
	}
	_, r, err := loadShare(tx, hexShare([16]byte(g.GetShare())))
	if err != nil {
		return false, err
	}
	grant, err := grantOf(r)
	return grant.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE, err
}
