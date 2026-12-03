package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"slices"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) registerExitGrants(add func(error)) {
	add(a.srv.HandleQuery("exit.participation.set", exitParticipationSetter{a}, state.Members))
	for _, name := range []string{"exit.offer", "exit.revoke"} {
		add(a.srv.HandleQuery(name, exitGrantQuery{a, name}, state.Members))
	}
	for _, name := range []string{"exit.add", "exit.remove", "exit.engines", "exit.status"} {
		add(a.srv.HandleQuery(name, exitQuery{a, name}, state.Members))
	}
	add(a.srv.HandleQuery("exits.shared", exitQuery{a, "exits.shared"}, state.Nodes))
}

type exitGrantQuery struct {
	a    *App
	name string
}

func (q exitGrantQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, forbidden()
	}
	if q.name == "exit.offer" {
		req := &apppb.CreateExitOffer{}
		if proto.Unmarshal(args, req) != nil {
			return nil, invalid("malformed Exit offer")
		}
		return q.a.createExitOffer(ctx, req)
	}
	req := &apppb.RevokeExitGrant{}
	if proto.Unmarshal(args, req) != nil || len(req.Id) != 16 {
		return nil, invalid("invalid Exit grant id")
	}
	a := q.a
	a.exitMu.Lock()
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		g, r, err := loadExitGrant(tx, hexShare([16]byte(req.Id)))
		if err != nil {
			return err
		}
		g.Revoked = true
		return saveExitGrant(tx, g, r)
	})
	if err == nil {
		for turn := range a.exitTurns[[16]byte(req.Id)] {
			turn.cancel()
		}
	}
	a.exitMu.Unlock()
	if err == nil && a.ShareTokens != nil {
		a.ShareTokens.CloseGuests([16]byte(req.Id))
	}
	return nil, err
}

func (a *App) createExitOffer(ctx context.Context, q *apppb.CreateExitOffer) ([]byte, error) {
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if a.exitOff.Load() {
		return nil, exitUnavailable()
	}
	now := time.Now()
	if !keywire.ValidName(q.Label) || strings.TrimSpace(q.Label) == "" {
		return nil, invalid("a grant needs a label of 1 to 64 bytes")
	}
	if len(q.Entries) == 0 || len(q.Entries) > maxExitEntries || len(q.InviteKey) != ed25519.PublicKeySize || q.ExpiresMs <= now.UnixMilli() || q.ExpiresMs > now.Add(366*24*time.Hour).UnixMilli() {
		return nil, invalid("choose entries and an expiry within one year")
	}
	if a.ShareTokens == nil || a.ShareNetwork == nil {
		return nil, invalid("Exit sharing is unavailable")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	g := &apppb.ExitGrant{Id: id[:], Label: q.Label, Entries: q.Entries, ExpiresMs: q.ExpiresMs, RedeemByMs: min(q.ExpiresMs, now.Add(15*time.Minute).UnixMilli())}
	token, err := a.ShareTokens.SignInvite(id, q.InviteKey, exitGrantMarker, time.UnixMilli(g.RedeemByMs))
	if err != nil {
		return nil, err
	}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, exitGrants)
		if err != nil {
			return err
		}
		if len(list) >= maxExitGrants {
			return busy()
		}
		seen := make(map[string]bool)
		for _, entry := range q.Entries {
			if !validAgentID(entry.GetAgent()) || entry.GetProvider() != "" && !validID(entry.GetProvider()) {
				return invalid("invalid Exit entry")
			}
			key := entry.Agent + "/" + entry.Provider
			if seen[key] {
				return invalid("duplicate Exit entry")
			}
			seen[key] = true
			if a.exitServer().Engines.Engine(entry.Agent) == nil {
				return invalid("agent does not answer bridges")
			}
			if err := mayUse(tx, entry.Agent, apppb.AgentUse_AGENT_USE_BRIDGE); err != nil {
				return err
			}
			if entry.Provider == "" {
				off, err := ownOff(tx, entry.Agent)
				if err != nil {
					return err
				}
				agent, err := loadAgent(tx, entry.Agent)
				if err != nil {
					return err
				}
				if off || agent.State == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
					return invalid("agent sign-in is unavailable")
				}
			} else {
				p, err := loadProvider(tx, entry.Provider)
				if err != nil {
					return err
				}
				if p.Kind == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
					return invalid("a bridge cannot be lent")
				}
				if _, err := a.engineWith(entry.Agent, p); err != nil {
					return invalid(err.Error())
				}
			}
		}
		if err := saveExitGrant(tx, g, &exitRecord{Grant: slices.Clone(exitGrantMarker), InviteKey: q.InviteKey}); err != nil {
			return err
		}
		return saveIDs(tx, exitGrants, append(list, hexShare(id)))
	})
	if err != nil {
		return nil, err
	}
	name := a.ShareNetwork.NetworkName()
	if a.Nodes != nil && a.Nodes.SelfName() != "" {
		name = a.Nodes.SelfName()
	}
	reach := a.ShareNetwork.ShareReach()
	return proto.Marshal(&apppb.ExitOffer{Invite: token, Network: reach.Network[:], HostKey: reach.NodeKey[:], Endpoints: reach.Endpoints, Relays: reach.Relays, Name: name})
}
