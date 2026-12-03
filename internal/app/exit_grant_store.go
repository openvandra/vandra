package app

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const exitGrants = "exit-grants"
const maxExitGrants = 256
const maxExitEntries = 32

type exitRecord struct {
	Grant     []byte
	InviteKey []byte
	Spent     bool
}

func loadExitGrant(tx state.Tx, id string) (*apppb.ExitGrant, *exitRecord, error) {
	b, ok, err := tx.Get(exitGrants, id)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, forbidden()
	}
	g := &apppb.ExitGrant{}
	if err := proto.Unmarshal(b, g); err != nil {
		return nil, nil, err
	}
	b, _, err = tx.Get(sharePrivate, "exit/"+id)
	if err != nil {
		return nil, nil, err
	}
	r := &exitRecord{}
	return g, r, json.Unmarshal(b, r)
}

func saveExitGrant(tx state.Tx, g *apppb.ExitGrant, r *exitRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	id := hexShare([16]byte(g.Id))
	if err := tx.Put(sharePrivate, "exit/"+id, b); err != nil {
		return err
	}
	return putMessage(tx, exitGrants, id, g)
}

func activeExit(g *apppb.ExitGrant, now time.Time) bool {
	return !g.Revoked && len(g.Caller) == 32 && now.UnixMilli() < g.ExpiresMs
}

func exitPeerGrant(tx state.Tx, peer keywire.Peer) (*apppb.ExitGrant, error) {
	if peer.Role != keywire.RoleGuest || peer.Guest == nil || !peer.Guest.Anonymous || peer.Guest.Share == ([16]byte{}) {
		return nil, forbidden()
	}
	g, r, err := loadExitGrant(tx, hexShare(peer.Guest.Share))
	if err != nil {
		return nil, err
	}
	if !r.Spent || !activeExit(g, time.Now()) || !bytes.Equal(g.Caller, peer.Key[:]) || !bytes.Equal(peer.Guest.Grant, r.Grant) {
		return nil, forbidden()
	}
	return g, nil
}

// Exit guests may invoke only bridge.turn and bridges.engines, scoped to
// their entries. keywire state itself replies before application dispatch to
// Info (protocol versions, frame/operation limits, outcome epoch) and
// unsupported envelope versions (Failure code "version", message naming the supported version, plus
// the supported-version list).
// These generic transport replies are the only exceptions; they grant
// no access to application state, logs, blobs, commands or other channels.
// Unknown command outcomes also have a generic keywire response (unknown plus
// outcome epoch), but Authorize refuses these through its existing public hook.
func (a *App) checkExitPeer(ctx context.Context, peer keywire.Peer, open *apppb.EngineOpen) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		g, err := exitPeerGrant(tx, peer)
		if err != nil || open == nil {
			return err
		}
		if !validAgentID(open.Agent) || open.Provider != "" && !validID(open.Provider) || len(open.Session) > 1024 {
			return invalid("malformed bridge")
		}
		for _, entry := range g.Entries {
			if entry.Agent != open.Agent || entry.Provider != open.Provider {
				continue
			}
			if open.Provider == "" {
				off, err := ownOff(tx, open.Agent)
				if err != nil {
					return err
				}
				agent, err := loadAgent(tx, open.Agent)
				if err != nil {
					return err
				}
				if off || agent.State == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
					return forbidden()
				}
			}
			if open.Provider != "" {
				p, err := loadProvider(tx, open.Provider)
				if err != nil {
					return err
				}
				if p.Kind == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
					return forbidden()
				}
			}
			return nil
		}
		return forbidden()
	})
}
