package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"os"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) sharedExits(ctx context.Context, peer keywire.Peer) ([]byte, error) {
	out := &apppb.SharedExits{}
	defer clearSharedRoots(out)
	err := a.eachEntity(ctx, exits, func(b []byte) {
		e := &apppb.Exit{}
		if proto.Unmarshal(b, e) != nil {
			return
		}
		record := &apppb.SharedExit{Exit: e}
		if !e.Removed {
			var err error
			record.PrivateKey, err = os.ReadFile(a.exitKeyPath(e.Id))
			if err != nil {
				return
			}
			record.SealRoot, err = a.readSealRoot(e.Id)
			if err != nil && !os.IsNotExist(err) {
				return
			}
			_ = a.srv.Update(ctx, func(tx state.Tx) error {
				record.Engines, err = loadExitOffer(tx, e.Id)
				return err
			})
		}
		out.Exits = append(out.Exits, record)
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

func validateSharedExit(s *apppb.SharedExit) error {
	e := s.GetExit()
	if !validID(e.GetId()) || !validProviderTime(e.GetChangedMs()) || e.ChangedMs > time.Now().Add(maxRelaySkew).UnixMilli() || len(e.Providers) > maxExitEntries {
		return invalid("invalid shared Exit")
	}
	for _, p := range e.Providers {
		if !validAgentID(p.GetAgent()) || p.GetProvider() != "" && !validID(p.Provider) || p.GetId() != exitProviderID(e.Id, p.GetAgent(), p.GetProvider()) {
			return invalid("invalid Exit provider")
		}
	}
	if len(s.SealRoot) != 0 && len(s.SealRoot) != 32 {
		return invalid("invalid Exit seal root")
	}
	if e.Removed {
		if len(s.SealRoot) != 0 || len(s.PrivateKey) != 0 || s.Engines != nil {
			return invalid("removed Exit carries an identity")
		}
		return nil
	}
	if s.Engines != nil {
		engines, err := checkSharedExitOffer(e.Id, s.Engines, time.Now())
		if err != nil {
			return err
		}
		s.Engines = engines
	}
	if err := checkExitAddress(e.Host); err != nil {
		return err
	}
	private, err := ecdh.X25519().NewPrivateKey(s.PrivateKey)
	if err != nil {
		return invalid("invalid Exit identity")
	}
	t, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain)
	if err != nil || !bytes.Equal(t.Grant, exitGrantMarker) || t.Kind != keywire.TokenShare || t.NodeKey != keywire.Key(e.Host.HostKey) || t.Grantee != (keywire.Grantee{ID: [32]byte(private.PublicKey().Bytes()), Anonymous: true}) {
		return invalid("invalid Exit share")
	}

	return nil
}

func (a *App) exitsLoop(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		if a.Nodes != nil && a.Secrets != "" {
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				b, err := cl.Query(ctx, "exit.shared", nil)
				if err != nil {
					return
				}
				defer clear(b)
				all := &apppb.SharedExits{}
				defer clearSharedRoots(all)
				if proto.Unmarshal(b, all) != nil || len(all.Exits) > maxExits {
					return
				}
				for _, s := range all.Exits {
					_ = a.mergeExit(ctx, s)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *App) mergeExit(ctx context.Context, s *apppb.SharedExit) error {
	if err := validateSharedExit(s); err != nil {
		return err
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		e := s.Exit
		old, err := loadExit(tx, e.Id)
		if err == nil && old.Removed {
			return nil
		}
		// The listing goes with any copy of the Exit, newer or not.
		if s.Engines != nil && !e.Removed {
			if err := mergeExitOffer(tx, s.Engines); err != nil {
				return err
			}
		}
		if !e.Removed && len(s.SealRoot) == 32 {
			root, mergeErr := a.sealRoot(e.Id, s.SealRoot)
			clear(root)
			if mergeErr != nil {
				return mergeErr
			}
		}
		if err == nil && old.ChangedMs >= e.ChangedMs {
			return nil
		}
		list, err := ids(tx, exits)
		if err != nil {
			return err
		}
		if !slices.Contains(list, e.Id) {
			if len(list) >= maxExits {
				return busy()
			}
			if err := saveIDs(tx, exits, append(list, e.Id)); err != nil {
				return err
			}
		}
		if e.Removed {
			if err := tx.Delete(exitOffers, e.Id); err != nil {
				return err
			}
		}
		return a.saveExit(tx, e, s.PrivateKey)
	})
	if err == nil && s.Exit.Removed {
		a.removeExitKeys(s.Exit.Id)
		a.closeExitConn(s.Exit.Id)
	}
	return err
}

func clearSharedRoots(all *apppb.SharedExits) {
	for _, s := range all.Exits {
		clear(s.GetSealRoot())
	}
}
