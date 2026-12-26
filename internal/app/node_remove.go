package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type bridgeCandidate struct {
	id         string
	updatedMs  int64
	keyVersion string
}

// PruneRemovedNodes drops local state tied to owner Nodes no longer in present
// (which includes conflicted owners so none is cleaned up by mistake):
// bridges pointing at those Nodes, their bridge-engines listings, per-session
// bridge key files, and queued messages addressed to sessions on those Nodes.
func (a *App) PruneRemovedNodes(ctx context.Context, present map[keywire.NodeID]struct{}) error {
	a.mu.Lock()
	a.presentNodes = maps.Clone(present)
	a.mu.Unlock()
	if a.srv == nil {
		return nil
	}
	var candidates []bridgeCandidate
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		var p apppb.Provider
		if proto.Unmarshal(b, &p) != nil || p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || p.GetExitId() != "" {
			return
		}
		node, ok := parseNodeID(p.GetNode())
		if !ok {
			return
		}
		if _, alive := present[node]; alive {
			return
		}
		candidates = append(candidates, bridgeCandidate{
			id:         p.GetId(),
			updatedMs:  p.GetUpdatedMs(),
			keyVersion: p.GetKeyVersion(),
		})
	}); err != nil {
		return err
	}
	var staleOffers []string
	var after uint64
	for {
		page, err := a.srv.Read(ctx, bridgeOffers, after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			if e.Deleted {
				continue
			}
			node, ok := parseNodeID(e.ID)
			if !ok {
				continue
			}
			if _, alive := present[node]; !alive {
				staleOffers = append(staleOffers, e.ID)
			}
		}
		if len(page.Rows) == 0 || after >= page.Head {
			break
		}
	}
	if a.beforePruneDelete != nil {
		a.beforePruneDelete()
	}
	var removedBridges []string
	if len(candidates) > 0 || len(staleOffers) > 0 {
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			removedBridges = removedBridges[:0]
			for _, cand := range candidates {
				b, ok, err := tx.Get(providers, cand.id)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				var p apppb.Provider
				if proto.Unmarshal(b, &p) != nil {
					continue
				}
				// Re-verify inside the write transaction so a concurrent
				// provider.save that retargeted or replaced this ID is never
				// deleted.
				if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || p.GetExitId() != "" {
					continue
				}
				if p.GetUpdatedMs() != cand.updatedMs || p.GetKeyVersion() != cand.keyVersion {
					continue
				}
				node, ok := parseNodeID(p.GetNode())
				if !ok {
					continue
				}
				if _, alive := present[node]; alive {
					continue
				}
				if err := forgetProviderMoves(tx, cand.id); err != nil {
					return err
				}
				if err := clearLocalPlan(tx, cand.id); err != nil {
					return err
				}
				if err := tx.Delete(providers, cand.id); err != nil {
					return err
				}
				removedBridges = append(removedBridges, cand.id)
				if len(removedBridges) == 1 && a.afterFirstPruneDelete != nil {
					if err := a.afterFirstPruneDelete(); err != nil {
						return err
					}
				}
			}
			for _, k := range staleOffers {
				if _, ok, err := tx.Get(bridgeOffers, k); err != nil {
					return err
				} else if ok {
					if err := tx.Delete(bridgeOffers, k); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if len(removedBridges) > 0 {
		if a.beforeSessionKeyCleanup != nil {
			a.beforeSessionKeyCleanup()
		}
		_ = a.dropUnnamedKeys(ctx)
		signal(a.keysChanged)
		a.forgetBridgeSessionKeys(ctx, removedBridges)
		signal(a.providersChanged)
	}
	a.failRemovedNodeMessages(ctx, present)
	return nil
}

// failRemovedOnStartup reconciles persisted queued messages loaded by
// loadOutbox against the owner set recorded at startup before the first retry.
func (a *App) failRemovedOnStartup(ctx context.Context) {
	a.mu.Lock()
	present := maps.Clone(a.presentNodes)
	a.mu.Unlock()
	if present == nil {
		return
	}
	a.failRemovedNodeMessages(ctx, present)
}

// forgetBridgeSessionKeys removes session bridge key files for removed provider
// ids, serialized with state updates and sessionBridgeKey so a bridge recreated
// under the same id keeps its new session key.
func (a *App) forgetBridgeSessionKeys(ctx context.Context, ids []string) {
	if a.Secrets == "" || len(ids) == 0 {
		return
	}
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		a.sessionKeysMu.Lock()
		defer a.sessionKeysMu.Unlock()
		for _, id := range ids {
			if _, err := loadProvider(tx, id); !isNotFound(err) {
				continue
			}
			paths, _ := filepath.Glob(filepath.Join(a.Secrets, sessionKeys, "*."+id))
			for _, p := range paths {
				_ = os.Remove(p)
			}
		}
		return nil
	})
}

func (a *App) failRemovedNodeMessages(ctx context.Context, present map[keywire.NodeID]struct{}) {
	network, _ := a.self()
	a.mu.Lock()
	ids := make([]string, 0, len(a.outbox))
	for id := range a.outbox {
		ids = append(ids, id)
	}
	a.mu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		m, err := a.message(ctx, id)
		if err != nil || m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
			continue
		}
		u, err := uri.Parse(m.GetTo())
		if err != nil || u.Kind != uri.KindSession {
			continue
		}
		if keywire.NetworkID(u.Network) != network {
			continue
		}
		if _, alive := present[keywire.NodeID(u.Node)]; alive {
			continue
		}
		_, _ = a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_FAILED, "its Node was removed from the Network")
	}
}
