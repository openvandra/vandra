package plugin

import (
	"context"
	"errors"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// maxRevokes bounds the permissions this Node holds revokes of: revokes
// are kept only for permissions the active generations' manifests ask
// for.
const maxRevokes = 4096

var ErrUnknownPermission = errors.New("plugin: no such permission")

// revokeKey names the revokes of one permission of one generation.
type revokeKey struct {
	instance   string
	generation Generation
	permission string
}

// revokes are, by permission and origin Node, the highest revoke number
// seen.
type revokes map[revokeKey]map[string]uint64

// seen refuses an input whose After names revokes this Node has not
// taken or received: an origin it holds none of, a number past the one
// it holds, or a zero, which names nothing. After is so never larger than
// what is held.
func (g *Grants) seen(in GrantInput) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	held := g.revokes[revokeKey{in.Instance, in.Generation, in.Permission}]
	for origin, n := range in.After {
		if h, ok := held[origin]; !ok || n == 0 || n > h {
			return ErrAfter
		}
	}
	return nil
}

// revoked reports whether a revoke after those gr supersedes was taken.
func (g *Grants) revoked(gr Grant) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for origin, n := range g.revokes[revokeKey{gr.Instance, gr.Generation, gr.Permission}] {
		if n > gr.After[origin] {
			return true
		}
	}
	return false
}

// Revoke takes a revoke of one permission of the active generation, every
// scope of it, at once on this Node: every later use is refused, and only
// a grant naming it overrides it. It answers this Node's number for it,
// which such a grant names under Grants.Node. A person or a token (whose
// level the API checked) may revoke.
//
// A revoke never fails open: with the table full of revokes of active
// instances, it ends the grants themselves instead, and answers 0, as
// there is no revoke for a later grant to name.
func (g *Grants) Revoke(ctx context.Context, instance string, gen Generation, permission string, by Caller) (uint64, []Record, error) {
	rec := Record{Kind: RecordRevoked, Instance: instance, Generation: gen, Permission: permission, By: by.String()}
	refuse := func(err error) (uint64, []Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return 0, []Record{rec}, err
	}
	if by.Device != nil && !by.Device.permanent() || by.Device == nil && by.Token == "" {
		return refuse(ErrNotPerson)
	}
	p, ok := permissions[permission]
	if !ok {
		return refuse(ErrUnknownPermission)
	}
	rec.Tier = p.Tier
	// Which generation is active is read under the lock that drops the
	// others' revokes: a revoke paused across a reinstall must not drop
	// the new generation's.
	g.mu.Lock()
	defer g.mu.Unlock()
	inst, err := active(ctx, g.Registrar, instance, gen)
	if err != nil {
		return refuse(err)
	}
	if _, ok := inst.request(permission); !ok {
		return refuse(ErrNotAsked)
	}
	if g.revokes == nil {
		g.revokes = revokes{}
	}
	g.retire(inst)
	k := revokeKey{instance, gen, permission}
	if g.revokes[k] == nil && len(g.revokes) >= maxRevokes {
		if err := g.sweep(ctx); err != nil {
			return refuse(err)
		}
	}
	if g.revokes[k] == nil && len(g.revokes) >= maxRevokes {
		if err := g.end(ctx, inst, permission); err != nil {
			return refuse(err)
		}
		rec.Reason = "revokes full: grants ended"
		return 0, []Record{rec}, nil
	}
	if g.revokes[k] == nil {
		g.revokes[k] = map[string]uint64{}
	}
	g.revokes[k][g.Node]++
	return g.revokes[k][g.Node], []Record{rec}, nil
}

// retire drops the revokes of inst's ended generations and of
// permissions its manifest no longer asks for, which can name nothing
// that runs. inst is read under g.mu, which the caller holds.
func (g *Grants) retire(inst Instance) {
	for k := range g.revokes {
		if k.instance != inst.ID {
			continue
		}
		if _, asked := inst.request(k.permission); inst.Removed || k.generation != inst.Generation || !asked {
			delete(g.revokes, k)
		}
	}
}

// sweep retires the revokes of every instance held, removed ones
// included. The caller holds g.mu.
func (g *Grants) sweep(ctx context.Context) error {
	seen := map[string]bool{}
	for k := range g.revokes {
		if seen[k.instance] {
			continue
		}
		seen[k.instance] = true
		inst, err := loadInstance(ctx, g.Registrar, k.instance)
		switch {
		case errors.Is(err, ErrStaleGeneration):
			inst = Instance{ID: k.instance, Removed: true}
		case err != nil:
			return err
		}
		g.retire(inst)
	}
	return nil
}

// end deletes the grants of permission of inst's active generation, every
// scope of it.
func (g *Grants) end(ctx context.Context, inst Instance, permission string) error {
	entries, err := g.Registrar.List(ctx, registrar.GrantPrefix(inst.ID, inst.Generation.String())+permission+"/")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, err := g.Registrar.Commit(ctx, registrar.Command{Kind: registrar.KindGrant, Key: e.Key,
			Instance: inst.ID, Generation: inst.Generation.String(), IfRevision: inst.revision}); err != nil {
			return err
		}
	}
	return nil
}

// forget retires instance's revokes once a use finds the generation it
// named ended: the instance changed. It reads the instance anew under
// g.mu, never trusting the read that found it ended.
func (g *Grants) forget(ctx context.Context, instance string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	inst, err := loadInstance(ctx, g.Registrar, instance)
	switch {
	case errors.Is(err, ErrStaleGeneration):
		inst = Instance{ID: instance, Removed: true}
	case err != nil:
		return
	}
	g.retire(inst)
}
