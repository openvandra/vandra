package app

import (
	"context"
	"errors"
	"fmt"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Authorize decides, from the catalogue alone, whether peer may make a
// request: the method or surface it names must be declared, for the kind
// of caller peer is, and, if declared so, only for a device paired for
// good. It is the State's Authorize, asked before any handler runs and
// again for open subscriptions when the roster changes; what a request
// says is checked once it is read, by authorizeGuest.
func (a *App) Authorize(ctx context.Context, r state.AuthRequest) error {
	caller, err := a.callerKind(ctx, r.Peer)
	if err != nil {
		return err
	}
	var callers api.Callers
	var method *api.Method
	permanent := false
	switch r.Kind {
	case state.KindCommand, state.KindQuery, state.KindOpenChannel, state.KindReadOutcome:
		if r.Kind == state.KindReadOutcome && r.Name == "" {
			// An outcome of a command the Node does not know: keywire
			// answers it unknown, to its submitter alone.
			return nil
		}
		m, ok := api.Node.Method(r.Name)
		kind := methodKinds[r.Kind]
		// The retired command only admits peers to an upgrade refusal.
		if r.Kind == state.KindCommand && r.Name == followSessionQuery {
			kind = apppb.MethodKind_METHOD_KIND_QUERY
		}
		if !ok || m.Kind != kind {
			return fmt.Errorf("%s is not declared a %s", r.Name, methodKinds[r.Kind])
		}
		callers, permanent, method = m.Callers, m.Permanent, m
	default:
		kind, ok := surfaceKinds[r.Kind]
		if !ok {
			return fmt.Errorf("unknown request kind %s", r.Kind)
		}
		s, ok := api.Node.Surface(kind, r.Name)
		if !ok {
			return fmt.Errorf("%s %q is not declared", kind, r.Name)
		}
		callers, permanent = s.Callers, s.Permanent
	}
	if !callers.Has(caller) {
		return fmt.Errorf("%s is not open to this caller", r.Name)
	}
	// Only a device may be paired for a while; a token or a Node is not
	// on the roster at all.
	if permanent && caller == api.ByDevice && !a.pairedForGood(r.Peer) {
		return fmt.Errorf("%s is not open to a device paired for a while", r.Name)
	}
	if caller == api.ByToken {
		// A token's request is a call of the Node's own HTTP API, which
		// checked what it says (authorizeTokenScope) before making it.
		t, _ := tokenFrom(ctx, r.Peer)
		if method == nil {
			return fmt.Errorf("%s is not a method", r.Name)
		}
		return a.authorizeTokenLevel(ctx, t, method)
	}
	return nil
}

var methodKinds = map[state.Kind]apppb.MethodKind{
	state.KindCommand:     apppb.MethodKind_METHOD_KIND_COMMAND,
	state.KindReadOutcome: apppb.MethodKind_METHOD_KIND_COMMAND,
	state.KindQuery:       apppb.MethodKind_METHOD_KIND_QUERY,
	state.KindOpenChannel: apppb.MethodKind_METHOD_KIND_CHANNEL,
}

var surfaceKinds = map[state.Kind]apppb.SurfaceKind{
	state.KindSubscribe:     apppb.SurfaceKind_SURFACE_KIND_COLLECTION,
	state.KindSubscribeLog:  apppb.SurfaceKind_SURFACE_KIND_LOG,
	state.KindReadLog:       apppb.SurfaceKind_SURFACE_KIND_LOG,
	state.KindReadBlob:      apppb.SurfaceKind_SURFACE_KIND_BLOB,
	state.KindWriteBlob:     apppb.SurfaceKind_SURFACE_KIND_BLOB_WRITE,
	state.KindSubscribeFeed: apppb.SurfaceKind_SURFACE_KIND_FEED,
	state.KindReadFeed:      apppb.SurfaceKind_SURFACE_KIND_FEED,
}

// callerKind is the kind of caller a peer is: another owner counts as a
// Node only while the roster has it as one of this Network's; a token is
// known from ctx alone.
func (a *App) callerKind(ctx context.Context, peer keywire.Peer) (api.Callers, error) {
	if _, ok := tokenFrom(ctx, peer); ok {
		return api.ByToken, nil
	}
	switch peer.Role {
	case keywire.RoleMember:
		return api.ByDevice, nil
	case keywire.RoleGuest:
		return api.ByGuest, nil
	case keywire.RoleOwner:
		if a.networkNode(peer) {
			return api.ByNode, nil
		}
		return 0, errors.New("an owner not of this Network")
	}
	return 0, errors.New("a peer of no role")
}

// pairedForGood says whether peer is a device the Network keeps, not one
// paired for a while.
func (a *App) pairedForGood(peer keywire.Peer) bool {
	if a.Devices == nil {
		return true
	}
	member, temporary := a.Devices.Standing(peer.Key.String())
	return member && !temporary
}

// temporary says whether peer is a device paired only for a while.
func (a *App) temporary(peer keywire.Peer) bool {
	if a.Devices == nil {
		return false
	}
	_, temporary := a.Devices.Standing(peer.Key.String())
	return temporary
}

// authorizeGuest checks, in tx, what a guest's request of method name
// says: the guest's share must be live, grant at least the method's
// level, and cover the session the request names, if it names one. It
// answers the share and its grant.
func (a *App) authorizeGuest(tx state.Tx, peer keywire.Peer, name string, payload []byte) (*apppb.Share, *apppb.Grant, error) {
	m, ok := api.Node.Method(name)
	if !ok || !m.Callers.Has(api.ByGuest) || peer.Guest == nil {
		return nil, nil, forbidden()
	}
	s, g, err := a.guestGrant(tx, peer, peer.Guest.Share[:])
	if err != nil {
		return nil, nil, err
	}
	if g.GetLevel() < m.Level {
		return nil, nil, forbidden()
	}
	if m.Session != nil {
		req := dynamicpb.NewMessage(m.Input)
		if err := proto.Unmarshal(payload, req); err != nil {
			return nil, nil, invalid("malformed payload")
		}
		if named := req.Get(m.Session).String(); named != "" && named != g.GetSession() {
			return nil, nil, forbidden()
		}
	}
	return s, g, nil
}
