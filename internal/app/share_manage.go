package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func manageName(name string) bool {
	switch name {
	case "share.model", "share.permission", "share.rename", "share.compact", "share.archive", "share.reorderQueue":
		return true
	}
	return false
}

func (a *App) manageCommand(_ context.Context, c state.Call, name string, g *apppb.Grant, guest *apppb.Guest) error {
	if g.GetLevel() != apppb.ShareLevel_SHARE_LEVEL_MANAGE {
		return forbidden()
	}
	var m proto.Message
	switch name {
	case "share.model":
		m = &apppb.SetModel{}
	case "share.permission":
		m = &apppb.SetPermission{}
	case "share.rename":
		m = &apppb.RenameSession{}
	case "share.compact":
		m = &apppb.CompactSession{}
	case "share.archive":
		m = &apppb.ArchiveSession{}
	case "share.reorderQueue":
		m = &apppb.ReorderQueue{}
	default:
		return forbidden()
	}
	if proto.Unmarshal(c.Payload, m) != nil {
		return invalid("malformed share command")
	}
	if p, ok := m.(*apppb.SetPermission); ok && p.GetLevel() == dangerous {
		// Only this Network's own devices approve for the session.
		return forbidden()
	}
	forceSession(m, g.GetSession())
	switch v := m.(type) {
	case *apppb.SetModel:
		return a.updateSessionCmd(c.Tx, c.Peer, &apppb.UpdateSession{
			SessionId: v.GetSessionId(),
			Provider:  proto.String(v.GetProvider()),
			Model:     proto.String(v.GetModel()),
			Effort:    proto.String(v.GetEffort()),
		})
	case *apppb.SetPermission:
		return a.updateSessionCmd(c.Tx, c.Peer, &apppb.UpdateSession{
			SessionId:          v.GetSessionId(),
			Permission:         proto.String(v.GetLevel()),
			PermissionRevision: proto.Int64(v.GetRevision()),
		})
	case *apppb.RenameSession:
		return a.updateSessionCmd(c.Tx, c.Peer, &apppb.UpdateSession{
			SessionId: v.GetSessionId(),
			Title:     proto.String(v.GetTitle()),
		})
	case *apppb.CompactSession:
		return a.compactAs(c.Tx, v, guest, "", "")
	case *apppb.ArchiveSession:
		return a.archive(c.Tx, v)
	case *apppb.ReorderQueue:
		return a.reorderQueue(c.Tx, v)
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
