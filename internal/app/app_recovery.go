package app

import (
	"context"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// The caller comes from the authenticated command, never from its payload.
func (a *App) recoveryCaller(ctx context.Context, peer keywire.Peer, op string) (*group.Node, string, error) {
	caller := a.pluginCaller(ctx, peer)
	if caller.Device == nil || !caller.Device.Member || caller.Device.Temporary {
		return nil, "", plugin.ErrNotPerson
	}
	if !ValidOp(op) {
		return nil, "", registrar.ErrInvalid
	}
	g := a.group.node.Load()
	if g == nil || !g.Bound() {
		return nil, "", registrar.ErrUnavailable
	}
	return g, caller.String(), nil
}

func (a *App) PreviewRecovery(ctx context.Context, peer keywire.Peer, op string, force bool) (group.RecoveryPlan, error) {
	g, principal, err := a.recoveryCaller(ctx, peer, op)
	if err != nil {
		return group.RecoveryPlan{}, err
	}
	return g.PreviewRecovery(ctx, group.RecoveryRequest{Principal: principal, Op: op, Force: force})
}

func (a *App) ExecuteRecovery(ctx context.Context, peer keywire.Peer, op string, force bool, consent [32]byte) (consensus.Epoch, error) {
	g, principal, err := a.recoveryCaller(ctx, peer, op)
	if err != nil {
		return consensus.Epoch{}, err
	}
	return g.ExecuteRecovery(ctx, group.RecoveryRequest{Principal: principal, Op: op, Force: force}, consent)
}

func (a *App) RecoveryResult(ctx context.Context, peer keywire.Peer, op string) (group.RecoveryResult, bool, error) {
	g, principal, err := a.recoveryCaller(ctx, peer, op)
	if err != nil {
		return group.RecoveryResult{}, false, err
	}
	r, ok := g.RecoveryResult(principal, op)
	return r, ok, nil
}

func (a *App) ApplyRecoveryReview(ctx context.Context, peer keywire.Peer, op string, c registrar.Command) (registrar.Result, error) {
	g, principal, err := a.recoveryCaller(ctx, peer, op)
	if err != nil {
		return registrar.Result{}, err
	}
	if c.Kind != registrar.KindConfirm && c.Kind != registrar.KindRetire {
		return registrar.Result{}, registrar.ErrInvalid
	}
	return g.Write(ctx, registrar.Proposal{VerifiedDevice: principal, Op: op, Principal: principal, At: time.Now().UnixMilli(), Command: c})
}

func (a *App) ResolveRecoveryCheckpoint(ctx context.Context, peer keywire.Peer, op string, proof group.Checkpoint) error {
	g, principal, err := a.recoveryCaller(ctx, peer, op)
	if err != nil {
		return err
	}
	return g.ResolveCheckpoint(ctx, principal, proof)
}

func (a *App) PurgePlugin(ctx context.Context, peer keywire.Peer, id string) error {
	p := a.plugins.Load()
	if p == nil || !plugin.ValidID(id) {
		return registrar.ErrInvalid
	}
	return p.grants.Purge(ctx, id, a.pluginCaller(ctx, peer))
}

// GrantMode reads the final grouped approval policy without executing a decision.
func (a *App) GrantMode(key string, grant, instance registrar.Revision) registrar.GrantMode {
	g := a.group.node.Load()
	if g == nil {
		return registrar.Denied
	}
	return g.Policy(key, grant, instance, true)
}
