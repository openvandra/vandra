package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type exitQuery struct {
	a    *App
	name string
}

func (q exitQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if q.name == "exit.shared" {
		return q.a.sharedExits(ctx, peer)
	}
	switch q.name {
	case "exit.status":
		if len(args) != 0 {
			return nil, invalid("unexpected Exit status arguments")
		}
		return q.a.exitStatuses(ctx)
	case "exit.add":
		req := &apppb.RedeemExit{}
		if proto.Unmarshal(args, req) != nil || req.Invitation == nil {
			return nil, invalid("malformed Exit redemption")
		}
		_, err := q.a.addExit(ctx, req.Invitation, req.DialAddresses)
		return nil, err
	case "exit.remove":
		req := &apppb.RemoveExit{}
		if proto.Unmarshal(args, req) != nil || !validID(req.Id) {
			return nil, invalid("invalid Exit id")
		}
		return nil, q.a.removeExit(ctx, req.Id)
	}
	return nil, forbidden()
}

func (a *App) removeExit(ctx context.Context, id string) error {
	err := a.update(ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, id)
		if err != nil {
			return err
		}
		e.Removed, e.ChangedMs = true, time.Now().UnixMilli()
		if err := tx.Delete(sharePrivate, "exit-dial/"+e.Id); err != nil {
			return err
		}
		if err := tx.Delete(exitOffers, e.Id); err != nil {
			return err
		}
		return a.saveExit(tx, e, nil)
	})
	if err == nil {
		a.removeExitKeys(id)
		a.closeExitConn(id)
	}
	return err
}

func exitRedeemKey(peer keywire.Key, id [16]byte) string {
	h := sha256.New()
	h.Write([]byte("vandra exit redeem\x00"))
	h.Write(peer[:])
	h.Write(id[:])
	return "exit-redeem/" + hex.EncodeToString(h.Sum(nil)[:16])
}

func exitIDForCommand(peer keywire.Key, id [16]byte) string {
	h := sha256.New()
	h.Write([]byte("vandra exit id\x00"))
	h.Write(peer[:])
	h.Write(id[:])
	var out [16]byte
	copy(out[:], h.Sum(nil))
	return uri.ID(out).String()
}

// addExitHandler serves command "exit.add" outside State's write tx, keeping
// one-time invite redemption idempotent by the command's key (Peer.Key, ID).
func (a *App) addExitHandler(ctx context.Context, call state.UnlockedCall) error {
	req := &apppb.RedeemExit{}
	if proto.Unmarshal(call.Payload, req) != nil || req.Invitation == nil {
		return invalid("malformed Exit redemption")
	}
	_, err := a.addExitFor(
		withActor(WithoutTx(ctx), deviceActor(call.Peer)),
		exitRedeemKey(call.Peer.Key, call.ID),
		exitIDForCommand(call.Peer.Key, call.ID),
		req.Invitation,
		req.DialAddresses,
	)
	return err
}

func (a *App) addExit(ctx context.Context, q *apppb.AddExit, addresses []string) (*apppb.Exit, error) {
	return a.addExitFor(ctx, "", "", q, addresses)
}

func (a *App) addExitFor(ctx context.Context, redeemKey, exitID string, q *apppb.AddExit, addresses []string) (*apppb.Exit, error) {
	ctx, finish, err := a.beginExitCall(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	_, err = exitDialContext(ctx, addresses)
	if err != nil {
		return nil, err
	}
	token, err := checkExitOffer(q.Offer, keywire.TokenInvite)
	if err != nil {
		return nil, err
	}
	if len(q.InvitePrivate) != ed25519.PrivateKeySize || !bytes.Equal(q.InvitePrivate[32:], token.InviteKey) || a.Secrets == "" {
		return nil, invalid("invalid Exit invitation key")
	}
	if exitID == "" {
		exitID = uri.NewID().String()
	}
	var existing, redeemed *apppb.Exit
	if err := a.update(ctx, func(tx state.Tx) error {
		if redeemKey != "" {
			if b, ok, err := tx.Get(exits, exitID); err != nil {
				return err
			} else if ok {
				e := &apppb.Exit{}
				if err := proto.Unmarshal(b, e); err != nil {
					return err
				}
				existing = e
				return tx.Delete(sharePrivate, redeemKey)
			}
			b, ok, err := tx.Get(sharePrivate, redeemKey)
			if err != nil {
				return err
			}
			if ok {
				var r apppb.Exit
				if proto.Unmarshal(b, &r) == nil && r.GetId() == exitID && len(r.GetShare()) > 0 {
					redeemed = &r
					return nil
				}
			}
		}
		list, err := ids(tx, exits)
		if err != nil {
			return err
		}
		if len(list) >= maxExits {
			return busy()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	var kp keywire.Keypair
	var share []byte
	if redeemed != nil {
		savedKP, err := a.exitKey(exitID)
		if err != nil {
			return nil, &state.Rejection{Code: "unavailable", Message: "redeemed Exit key could not be read"}
		}
		kp, share = savedKP, redeemed.Share
	}
	if len(share) == 0 {
		root, err := a.sealRoot(exitID, nil)
		if err != nil {
			return nil, err
		}
		clear(root)
		kp, err = keywire.GenerateKeypair()
		if err != nil {
			return nil, err
		}
		conn, err := dialExit(ctx, q.Offer, kp, q.Offer.Invite, q.InvitePrivate, addresses)
		if err != nil {
			return nil, err
		}
		share, err = conn.AcceptInvite(ctx, q.Offer.Invite, q.InvitePrivate, nil, nil)
		_ = conn.Close()
		if err != nil {
			return nil, err
		}
		// Persist the redeemed key and grant immediately so a resend after a
		// crash or transient error reuses them instead of re-redeeming the
		// spent one-time invite.
		if redeemKey != "" {
			if err := a.writeExitKey(exitID, kp.Private[:]); err != nil {
				return nil, err
			}
			if err := a.update(ctx, func(tx state.Tx) error {
				return putMessage(tx, sharePrivate, redeemKey, &apppb.Exit{Id: exitID, Host: q.Offer, Share: share})
			}); err != nil {
				return nil, err
			}
		}
	}
	if a.afterExitRedeem != nil {
		if err := a.afterExitRedeem(); err != nil {
			return nil, plainExitError(err)
		}
	}
	// Remote or listing failures after redemption return plain errors so the
	// redeemed grant survives and a resend retries without re-redeeming.
	conn, err := dialExit(ctx, q.Offer, kp, share, nil, addresses)
	if err != nil {
		return nil, plainExitError(err)
	}
	defer func() { _ = conn.Close() }()
	cl, err := state.NewClient(conn, state.ClientOptions{})
	if err != nil {
		return nil, plainExitError(err)
	}
	asked := time.Now()
	b, err := cl.Query(ctx, enginesQuery, nil)
	if err != nil {
		return nil, plainExitError(err)
	}
	listed := &apppb.Engines{}
	if len(b) > maxExitListing || proto.Unmarshal(b, listed) != nil {
		return nil, errors.New("invalid Exit engines")
	}
	engines, err := checkExitEngines(listed, time.Now())
	if err != nil {
		return nil, plainExitError(err)
	}
	e := &apppb.Exit{Id: exitID, Host: q.Offer, Share: share, ChangedMs: time.Now().UnixMilli()}
	for _, engine := range engines.Engines {
		if engine.Own {
			e.Providers = append(e.Providers, &apppb.ExitProvider{Id: exitProviderID(e.Id, engine.Agent, ""), Agent: engine.Agent})
		}
		for _, p := range engine.Providers {
			e.Providers = append(e.Providers, &apppb.ExitProvider{Id: exitProviderID(e.Id, engine.Agent, p.Id), Agent: engine.Agent, Provider: p.Id})
		}
	}
	if len(e.Providers) == 0 || len(e.Providers) > maxExitEntries {
		return nil, errors.New("exit has no usable entries or too many entries")
	}
	err = a.update(ctx, func(tx state.Tx) error {
		if b, ok, err := tx.Get(exits, e.Id); err != nil {
			return err
		} else if ok {
			existing := &apppb.Exit{}
			if err := proto.Unmarshal(b, existing); err != nil {
				return err
			}
			e = existing
			if redeemKey != "" {
				return tx.Delete(sharePrivate, redeemKey)
			}
			return nil
		}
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
		if err := putMessage(tx, exitOffers, e.Id, &apppb.ExitEngines{ExitId: e.Id, Engines: engines, FetchedMs: asked.UnixMilli(), TriedMs: asked.UnixMilli()}); err != nil {
			return err
		}
		if !slices.Contains(list, e.Id) {
			list = append(list, e.Id)
		}
		if err := saveIDs(tx, exits, list); err != nil {
			return err
		}
		if redeemKey != "" {
			return tx.Delete(sharePrivate, redeemKey)
		}
		return nil
	})
	if err != nil {
		var rej *state.Rejection
		if redeemKey != "" && errors.As(err, &rej) {
			_ = a.update(context.WithoutCancel(ctx), func(tx state.Tx) error { return tx.Delete(sharePrivate, redeemKey) })
			a.removeExitKeys(exitID)
		}
		return nil, err
	}
	a.refreshExitAddresses(ctx, cl, e)
	return e, nil
}

// plainExitError turns a remote or post-redemption rejection into a plain error
// so keywire records nothing and a resend retries using the redeemed grant.
func plainExitError(err error) error {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return errors.New(rej.Message)
	}
	return err
}

func (a *App) writeExitKey(id string, private []byte) error {
	path := a.exitKeyPath(id)
	if err := os.MkdirAll(dirOf(path), 0o700); err != nil {
		return err
	}
	return writeFile(dirOf(path), path, private)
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
		if err := a.writeExitKey(e.Id, private); err != nil {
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
