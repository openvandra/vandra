package app

import (
	"context"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/plugin"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	pluginOpQuery       = "plugin.op"
	pluginListQuery     = "plugin.list"
	pluginInfoQuery     = "plugin.info"
	pluginStatsQuery    = "plugin.stats"
	pluginEnableCommand = "plugin.enable"
	pluginDisable       = "plugin.disable"
	pluginGrantCommand  = "plugin.grant"
	pluginRevoke        = "plugin.revoke"
	pluginRestart       = "plugin.restart"
	pluginRetry         = "plugin.retry"
)

func (r *catalogued) registerPlugins(a *App) {
	r.HandleQuery(pluginOpQuery, pluginQuery(a.pluginOp))
	r.HandleQuery(pluginListQuery, pluginQuery(a.listPlugins))
	r.HandleQuery(pluginInfoQuery, pluginQuery(a.pluginInfo))
	r.HandleQuery(pluginStatsQuery, pluginQuery(a.pluginStats))
	r.HandleUnlocked(pluginEnableCommand, unlockedCommand(a.enablePlugin))
	r.HandleUnlocked(pluginDisable, unlockedCommand(a.disablePlugin))
	r.HandleUnlocked(pluginGrantCommand, unlockedCommand(a.grantPlugin))
	r.HandleUnlocked(pluginRevoke, unlockedCommand(a.revokePlugin))
	r.HandleUnlocked(pluginRestart, unlockedCommand(a.restartPlugin))
	r.HandleUnlocked(pluginRetry, unlockedCommand(a.retryPlugin))
}

type pluginQuery func(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error)

func (f pluginQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	return f(ctx, peer, args)
}

// errNotHosted is a change of an instance this Node does not run as a
// plugin yet: it still runs as it did before plugins, which the change
// would not reach.
var errNotHosted = &state.Rejection{Code: "unavailable", Message: "not yet hosted as a plugin"}

// pluginCaller is who peer is to the plugin kernel: a token, or a device
// as the roster has it now, the Node's command line included.
func (a *App) pluginCaller(ctx context.Context, peer keywire.Peer) plugin.Caller {
	if t, ok := tokenFrom(ctx, peer); ok {
		return plugin.Caller{Token: t.GetId()}
	}
	d := plugin.Device{Key: hex.EncodeToString(peer.Key[:]), Member: peer.Role == keywire.RoleMember}
	d.Temporary = d.Member && !a.pairedForGood(peer)
	return plugin.Caller{Device: &d}
}

// pluginError is err as a caller is told it.
func pluginError(err error) error {
	var rej *state.Rejection
	switch {
	case err == nil:
		return nil
	case errors.As(err, &rej):
		return err
	case errors.Is(err, plugin.ErrDisableUnkept):
		return &state.Rejection{Code: "unavailable", Message: err.Error()}
	case errors.Is(err, plugin.ErrNotPerson):
		return &state.Rejection{Code: "forbidden", Message: err.Error()}
	case errors.Is(err, registrar.ErrUnavailable):
		return &state.Rejection{Code: "unavailable", Message: "this Node cannot widen what plugins may do: it needs the consensus group"}
	case errors.Is(err, plugin.ErrStaleGeneration):
		return &state.Rejection{Code: "not_found", Message: "no such plugin, or not its active generation"}
	case errors.Is(err, plugin.ErrNoProposal):
		return &state.Rejection{Code: "not_found", Message: err.Error()}
	case errors.Is(err, registrar.ErrConflict), errors.Is(err, registrar.ErrStaleInstance):
		return &state.Rejection{Code: "conflict", Message: "the plugin changed meanwhile; read it again"}
	case errors.Is(err, plugin.ErrConfirmation), errors.Is(err, plugin.ErrNotOffered), errors.Is(err, plugin.ErrNotAsked),
		errors.Is(err, plugin.ErrUnknownPermission), errors.Is(err, plugin.ErrAfter):
		return invalid(err.Error())
	}
	return err
}

// auditPlugin writes what the kernel recorded to the audit log.
func (a *App) auditPlugin(ctx context.Context, recs []plugin.Record) error {
	// Successful grants are audited by registrarStore in the grant transaction.
	if len(recs) == 0 || len(recs) == 1 && recs[0].Kind == plugin.RecordGranted {
		return nil
	}
	return a.srv.Update(context.WithoutCancel(ctx), func(tx state.Tx) error {
		for _, r := range recs {
			e, err := r.Event()
			if err != nil {
				return err
			}
			if err := a.auditEvent(tx, e); err != nil {
				return err
			}
		}
		return nil
	})
}

// pluginAct ends a plugin write: its records audited, its error told.
func (a *App) pluginAct(ctx context.Context, recs []plugin.Record, err error, answer proto.Message) ([]byte, error) {
	if aerr := a.auditPlugin(ctx, recs); aerr != nil && err == nil {
		return nil, aerr
	}
	if err != nil {
		return nil, pluginError(err)
	}
	if answer == nil {
		return nil, nil
	}
	return proto.Marshal(answer)
}

func decodePlugin[M any, PM interface {
	*M
	proto.Message
}](args []byte) (PM, error) {
	m := PM(new(M))
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed request")
	}
	return m, nil
}

func (a *App) instanceView(p *plugins, in plugin.Instance) *apppb.PluginInstance {
	v := &apppb.PluginInstance{Id: in.ID, Kind: string(in.Kind()), Generation: in.Generation.String(),
		Enabled: !in.Disabled, DisabledHere: p.grants.DisabledHere(in), Hosted: hosted(in)}
	if m := in.Manifest(); m != nil {
		v.Name, v.Version, v.Driver = m.Name, m.Version, string(m.Driver)
	}
	for _, r := range in.Permissions {
		v.Asks = append(v.Asks, r.Name)
	}
	return v
}

func (a *App) listPlugins(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if _, err := decodePlugin[apppb.ListPlugins](args); err != nil {
		return nil, err
	}
	p, err := a.pluginsLoaded()
	if err != nil {
		return nil, err
	}
	all, err := plugin.Instances(ctx, p.reg)
	if err != nil {
		return nil, err
	}
	out := &apppb.ListedPlugins{}
	for _, in := range all {
		if !in.Removed {
			out.Plugins = append(out.Plugins, a.instanceView(p, in))
		}
	}
	return proto.Marshal(out)
}

// loadPlugin answers the instance a request names.
func (a *App) loadPlugin(ctx context.Context, id string) (*plugins, plugin.Instance, error) {
	p, err := a.pluginsLoaded()
	if err != nil {
		return nil, plugin.Instance{}, err
	}
	if !plugin.ValidID(id) {
		return nil, plugin.Instance{}, invalid("invalid plugin id")
	}
	in, err := plugin.LoadInstance(ctx, p.reg, id)
	if err == nil && in.Removed {
		err = plugin.ErrStaleGeneration
	}
	return p, in, pluginError(err)
}

func (a *App) pluginInfo(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.ReadPlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	grants, err := p.grants.GrantsOf(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	out := &apppb.PluginDetail{Plugin: a.instanceView(p, in), Fresh: p.reg.Fresh()}
	for _, g := range grants {
		out.Grants = append(out.Grants, &apppb.PluginGrant{Permission: g.Permission, Tier: g.Tier.String(), ScopeKind: g.Scope.Kind,
			ScopeId: g.Scope.ID, ExpiresMs: g.ExpiresMs, Permanent: g.Permanent, MaxAgeMs: g.MaxAgeMs, Revoked: g.Revoked})
	}
	return proto.Marshal(out)
}

func (a *App) pluginStats(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.ReadPlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(p.stats.get(in.ID).proto(in.ID))
}

func (a *App) enablePlugin(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.EnablePlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	if !hosted(in) {
		return nil, errNotHosted
	}
	caller := a.pluginCaller(ctx, peer)
	a.routerMu.Lock()
	recs, err := p.grants.Enable(ctx, in.ID, caller)
	if err == nil {
		err = a.publishRoutersLocked(context.WithoutCancel(ctx))
	}
	a.routerMu.Unlock()
	return a.pluginAct(ctx, recs, err, nil)
}

// stopsConfirmed refuses a token narrowing an agent or admission
// instance without confirming it stops one.
func stopsConfirmed(caller plugin.Caller, in plugin.Instance, confirm string) error {
	k := in.Kind()
	if caller.Token == "" || k != plugin.KindAgent && k != plugin.KindAdmission {
		return nil
	}
	if confirm != "stops "+string(k) {
		return invalid(`confirm "stops ` + string(k) + `" to narrow this plugin`)
	}
	return nil
}

func (a *App) disablePlugin(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.DisablePlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	caller := a.pluginCaller(ctx, peer)
	if err := stopsConfirmed(caller, in, m.GetConfirm()); err != nil {
		return nil, err
	}
	if !hosted(in) {
		return nil, errNotHosted
	}
	a.routerMu.Lock()
	d, recs, err := p.grants.Disable(ctx, in.ID, caller)
	out := &apppb.Disabled{}
	if d.Err != nil {
		out.NotWritten = pluginError(d.Err).Error()
	}
	if err == nil || errors.Is(err, plugin.ErrDisableUnkept) {
		if publishErr := a.publishRoutersLocked(context.WithoutCancel(ctx)); err == nil {
			err = publishErr
		}
	}
	a.routerMu.Unlock()
	return a.pluginAct(ctx, recs, err, out)
}

func (a *App) grantPlugin(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.GrantPlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	if !hosted(in) {
		return nil, errNotHosted
	}
	caller := a.pluginCaller(ctx, peer)
	perm, ok := plugin.LookupPermission(m.GetPermission())
	if !ok {
		return nil, invalid(plugin.ErrUnknownPermission.Error())
	}
	out := &apppb.GrantedPlugin{Tier: perm.Tier.String(), Risk: perm.Risk}
	gen := in.Generation
	if m.GetGeneration() != "" {
		if err := gen.UnmarshalText([]byte(m.GetGeneration())); err != nil {
			return nil, invalid("invalid generation")
		}
	}
	scope := plugin.Scope{Kind: m.GetScopeKind(), ID: m.GetScopeId()}
	if m.ScopeKind == nil && scope.ID == "" {
		scope = plugin.Network
	}
	if err := scope.Validate(); err != nil || strings.Contains(scope.ID, "=") || strings.TrimSpace(scope.ID) != scope.ID {
		return nil, invalid("invalid grant scope")
	}
	const maxMillis = math.MaxInt64 / int64(time.Millisecond)
	if m.ForMs != nil && (m.GetForMs() < 1000 || m.GetForMs() > maxMillis) ||
		m.MaxAgeMs != nil && (m.GetMaxAgeMs() <= 0 || m.GetMaxAgeMs() > maxMillis) {
		return nil, invalid("invalid grant duration")
	}
	gi := plugin.GrantInput{Instance: in.ID, Generation: gen, Permission: m.GetPermission(), Scope: scope,
		For: time.Duration(m.GetForMs()) * time.Millisecond, Permanent: m.GetPermanent(),
		MaxAge: time.Duration(m.GetMaxAgeMs()) * time.Millisecond, After: m.GetAfter(), Typed: m.GetTyped()}
	if m.GetProposal() != "" {
		if caller.Device == nil {
			return nil, pluginError(plugin.ErrNotPerson)
		}
		recs, err := p.grants.Confirm(ctx, plugin.Confirmation{Expected: &gi, Proposal: m.GetProposal(), Typed: m.GetTyped(), Permanent: m.GetPermanent()}, *caller.Device)
		for _, r := range recs {
			if !r.Expires.IsZero() {
				out.ExpiresMs = r.Expires.UnixMilli()
			}
		}
		return a.pluginAct(ctx, recs, err, out)
	}
	// An elevated grant not yet typed is answered with its risk, for the
	// person to read before typing; nothing is granted.
	if perm.Tier == plugin.Elevated && m.GetTyped() == "" {
		return proto.Marshal(out)
	}
	id, recs, err := p.grants.Grant(ctx, gi, caller)
	out.Proposal = id
	for _, r := range recs {
		if !r.Expires.IsZero() {
			out.ExpiresMs = r.Expires.UnixMilli()
		}
	}
	return a.pluginAct(ctx, recs, err, out)
}

func (a *App) revokePlugin(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.RevokePlugin](args)
	if err != nil {
		return nil, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, err
	}
	caller := a.pluginCaller(ctx, peer)
	if err := stopsConfirmed(caller, in, m.GetConfirm()); err != nil {
		return nil, err
	}
	if !hosted(in) {
		return nil, errNotHosted
	}
	gen := in.Generation
	if m.GetGeneration() != "" {
		if err := gen.UnmarshalText([]byte(m.GetGeneration())); err != nil {
			return nil, invalid("invalid generation")
		}
	}
	r, recs, err := p.grants.Revoke(ctx, in.ID, gen, m.GetPermission(), caller)
	if err == nil {
		a.pluginChanged(in.ID)
	}
	return a.pluginAct(ctx, recs, err, &apppb.RevokedPlugin{N: r.N, Node: p.grants.Node, Ended: r.Ended})
}

// runnable answers the instance a restart or retry names, checked as a
// start is: its active generation, enabled here, and hosted.
func (a *App) runnable(ctx context.Context, args []byte) (*plugins, plugin.Instance, error) {
	m, err := decodePlugin[apppb.RestartPlugin](args)
	if err != nil {
		return nil, plugin.Instance{}, err
	}
	p, in, err := a.loadPlugin(ctx, m.GetInstance())
	if err != nil {
		return nil, in, err
	}
	if !hosted(in) {
		return nil, in, errNotHosted
	}
	if _, err := p.grants.Enabled(ctx, in.ID); err != nil {
		return nil, in, &state.Rejection{Code: "failed_precondition", Message: err.Error()}
	}
	return p, in, nil
}

func (a *App) restartPlugin(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	p, in, err := a.runnable(ctx, args)
	if err != nil {
		return nil, err
	}
	// An in-process plugin holds no process to start again: a restart
	// forgets its failures.
	p.stats.get(in.ID).reset()
	a.pluginChanged(in.ID)
	return nil, nil
}

func (a *App) retryPlugin(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if _, _, err := a.runnable(ctx, args); err != nil {
		return nil, err
	}
	// Nothing in process fails to start, and no migration runs yet.
	return nil, &state.Rejection{Code: "failed_precondition", Message: "nothing to retry"}
}

// pluginChanged tells what runs plugins that instance id changed.
func (a *App) pluginChanged(string) {
	_ = a.publishRouters(context.Background())
}
