package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"os"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type exitQuery struct {
	a    *App
	name string
}

func (q exitQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if q.name == "exits.shared" {
		return q.a.sharedExits(ctx, peer)
	}
	if !device(peer) {
		return nil, forbidden()
	}
	switch q.name {
	case "exit.status":
		if len(args) != 0 {
			return nil, invalid("unexpected Exit status arguments")
		}
		return q.a.exitStatuses(ctx)
	case "exit.add":
		req := &apppb.AddExit{}
		if proto.Unmarshal(args, req) != nil {
			return nil, invalid("malformed Exit")
		}
		return nil, q.a.addExit(ctx, req, nil)
	case "exit.redeem":
		req := &apppb.RedeemExit{}
		if proto.Unmarshal(args, req) != nil || req.Invitation == nil {
			return nil, invalid("malformed Exit redemption")
		}
		return nil, q.a.addExit(ctx, req.Invitation, req.DialAddresses)
	case "exit.remove":
		req := &apppb.RemoveExit{}
		if proto.Unmarshal(args, req) != nil || !validID(req.Id) {
			return nil, invalid("invalid Exit id")
		}
		err := q.a.srv.Update(ctx, func(tx state.Tx) error {
			e, err := loadExit(tx, req.Id)
			if err != nil {
				return err
			}
			e.Removed, e.ChangedMs = true, time.Now().UnixMilli()
			if err := tx.Delete(sharePrivate, "exit-dial/"+e.Id); err != nil {
				return err
			}
			return q.a.saveExit(tx, e, nil)
		})
		if err == nil {
			_ = os.Remove(q.a.exitKeyPath(req.Id))
		}
		return nil, err
	case "exit.engines":
		req := &apppb.RemoveExit{}
		if proto.Unmarshal(args, req) != nil || !validID(req.Id) {
			return nil, invalid("invalid Exit id")
		}
		return q.a.refreshExitEngines(ctx, req.Id)
	}
	return nil, forbidden()
}

func (a *App) addExit(ctx context.Context, q *apppb.AddExit, addresses []string) error {
	ctx, finish, err := a.beginExitCall(ctx)
	if err != nil {
		return err
	}
	defer finish()
	_, err = exitDialContext(ctx, addresses)
	if err != nil {
		return err
	}
	token, err := checkExitOffer(q.Offer, keywire.TokenInvite)
	if err != nil {
		return err
	}
	if len(q.InvitePrivate) != ed25519.PrivateKeySize || !bytes.Equal(q.InvitePrivate[32:], token.InviteKey) || a.Secrets == "" {
		return invalid("invalid Exit invitation key")
	}
	kp, err := keywire.GenerateKeypair()
	if err != nil {
		return err
	}
	conn, err := dialExit(ctx, q.Offer, kp, q.Offer.Invite, q.InvitePrivate, addresses)
	if err != nil {
		return err
	}
	share, err := conn.AcceptInvite(ctx, q.Offer.Invite, q.InvitePrivate, nil, nil)
	_ = conn.Close()
	if err != nil {
		return err
	}
	conn, err = dialExit(ctx, q.Offer, kp, share, nil, addresses)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	cl, err := state.NewClient(conn, state.ClientOptions{})
	if err != nil {
		return err
	}
	b, err := cl.Query(ctx, enginesQuery, nil)
	if err != nil {
		return err
	}
	engines := &apppb.Engines{}
	if proto.Unmarshal(b, engines) != nil || len(engines.Engines) > maxExitEntries {
		return invalid("invalid Exit engines")
	}
	e := &apppb.Exit{Id: uri.NewID().String(), Host: q.Offer, Share: share, ChangedMs: time.Now().UnixMilli()}
	for _, engine := range engines.Engines {
		if engine.Own {
			e.Providers = append(e.Providers, &apppb.ExitProvider{Id: exitProviderID(e.Id, engine.Agent, ""), Agent: engine.Agent})
		}
		for _, p := range engine.Providers {
			if p.Kind == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
				return invalid("Exit offered a bridge")
			}
			e.Providers = append(e.Providers, &apppb.ExitProvider{Id: exitProviderID(e.Id, engine.Agent, p.Id), Agent: engine.Agent, Provider: p.Id})
		}
	}
	if len(e.Providers) == 0 || len(e.Providers) > maxExitEntries {
		return invalid("Exit has no usable entries or too many entries")
	}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, exits)
		if err != nil {
			return err
		}
		if len(list) >= maxExits {
			return busy()
		}
		if err := a.saveExit(tx, e, kp.Private[:]); err != nil {
			return err
		}
		if err := saveExitDialAddresses(tx, e.Id, addresses); err != nil {
			return err
		}
		return saveIDs(tx, exits, append(list, e.Id))
	})
	if err == nil {
		a.refreshExitAddresses(ctx, cl, e)
		a.finishExitDiscovery(e.Id, engines, 0, nil)
	}
	return err
}

// exitProviderName is the name a borrowed provider is given, which follows
// the Exit's until changed by hand.
func exitProviderName(exit, agent string) string {
	return truncate(exit+" · "+agent+" (Exit)", maxProviderName)
}

// renameExitProviders gives e's providers still named after the Exit's
// old name the name that follows its current one.
func renameExitProviders(tx state.Tx, e *apppb.Exit, old string) error {
	for _, p := range e.Providers {
		row, err := loadProvider(tx, p.Id)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if row.Name != exitProviderName(old, p.Agent) {
			continue
		}
		row.Name = exitProviderName(e.Host.Name, p.Agent)
		if err := putMessage(tx, providers, row.Id, row); err != nil {
			return err
		}
	}
	return nil
}

func exitProviderID(id, agent, provider string) string {
	sum := sha256.Sum256([]byte(id + "/" + agent + "/" + provider))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:16]))
}

func (a *App) saveExit(tx state.Tx, e *apppb.Exit, private []byte) error {
	if len(private) > 0 {
		if err := os.MkdirAll(dirOf(a.exitKeyPath(e.Id)), 0o700); err != nil {
			return err
		}
		if err := writeFile(dirOf(a.exitKeyPath(e.Id)), a.exitKeyPath(e.Id), private); err != nil {
			return err
		}
	}
	// Providers still under the name they were given follow the Exit's,
	// as it changes here or on another Node.
	if b, ok, err := tx.Get(exits, e.Id); err != nil {
		return err
	} else if old := (&apppb.Exit{}); ok && !e.Removed && proto.Unmarshal(b, old) == nil && old.GetHost().GetName() != e.Host.Name {
		if err := renameExitProviders(tx, e, old.Host.Name); err != nil {
			return err
		}
	}
	var hostNode keywire.NodeID
	if !e.Removed {
		token, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain)
		if err != nil {
			return err
		}
		hostNode = token.Node
	}
	for _, p := range e.Providers {
		if e.Removed {
			if err := tx.Delete(providers, p.Id); err != nil {
				return err
			}
			continue
		}
		_, err := loadProvider(tx, p.Id)
		if isNotFound(err) {
			if err := a.saveProvider(tx, &apppb.SaveProvider{Id: p.Id, Name: exitProviderName(e.Host.Name, p.Agent), Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: hostNode.String(), Engine: p.Agent, EngineProvider: p.Provider}); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		row, err := loadProvider(tx, p.Id)
		if err != nil {
			return err
		}
		row.ExitId = e.Id
		if err := putMessage(tx, providers, row.Id, row); err != nil {
			return err
		}
	}
	return putMessage(tx, exits, e.Id, e)
}
