package plugin

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// maxRevokes bounds the permissions this Node holds revokes of: a revoke
// is taken only of a permission an active generation's manifest asks for.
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
	key := revokeKey{in.Instance, in.Generation, in.Permission}
	held := g.revokes[key]
	for origin, n := range in.After {
		h := held[origin]
		if g.Authority != nil {
			h = max(h, g.Authority.Watermark(in.Instance, in.Generation.String(), in.Permission, origin))
		}
		// Uses are fenced immediately, but grants may acknowledge only durable revokes.
		if origin == g.Node && g.pending != nil && *g.pending == key {
			h = g.previous
		}
		if n == 0 || n > h {
			return ErrAfter
		}
	}
	return nil
}

// revoked reports whether a revoke after those gr supersedes was taken.
// The caller holds g.mu.
func (g *Grants) revoked(gr Grant) bool {
	if g.Authority != nil && g.Authority.Restricted(gr.Instance, gr.Generation.String(), gr.Permission, gr.After) {
		return true
	}
	for origin, n := range g.revokes[revokeKey{gr.Instance, gr.Generation, gr.Permission}] {
		if n > gr.After[origin] {
			return true
		}
	}
	return false
}

// Revoke takes a revoke of one permission of the active generation, every
// scope of it, at once on this Node: every later use is refused, only a
// grant naming it overrides it, and the proposals of it waiting are
// dropped. A person or a token (whose level the API checked) may revoke.
//
// A revoke never fails open: with the table full of revokes of active
// instances, it ends the grants themselves instead, and says it kept no
// revoke.
func (g *Grants) Revoke(ctx context.Context, instance string, gen Generation, permission string, by Caller) (Revocation, []Record, error) {
	rec := Record{Kind: RecordRevoked, Instance: instance, Generation: gen, Permission: permission, By: by.String()}
	refuse := func(err error) (Revocation, []Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return Revocation{}, []Record{rec}, err
	}
	if by.Device != nil && !by.Device.permanent() || by.Device == nil && by.Token == "" {
		return refuse(ErrNotPerson)
	}
	p, ok := permissions[permission]
	if !ok {
		return refuse(ErrUnknownPermission)
	}
	rec.Tier = p.Tier
	if g.Authority != nil {
		in, err := g.AppliedInstance(ctx, instance)
		if err != nil {
			return refuse(err)
		}
		if in.Generation != gen || in.Removed {
			return refuse(ErrStaleGeneration)
		}
		if _, ok := in.request(permission); !ok {
			return refuse(ErrNotAsked)
		}
		g.mu.Lock()
		g.dropProposals(instance, gen, permission)
		g.mu.Unlock()
		r, err := g.take(in, "revoke", permission, by)
		if err != nil {
			return refuse(err)
		}
		if r.Effect == "isolate" {
			rec.Reason = "generation isolated"
			return Revocation{Ended: true}, []Record{rec}, nil
		}
		if r.End {
			rec.Reason = "permission ended"
			return Revocation{Ended: true}, []Record{rec}, nil
		}
		return Revocation{N: r.Hi}, []Record{rec}, nil
	}
	finish := g.beginWrite()
	defer finish()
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
	g.dropProposals(instance, gen, permission)
	k := revokeKey{instance, gen, permission}
	if g.revokes[k] == nil && len(g.revokes) >= maxRevokes {
		if err := g.sweep(ctx); err != nil {
			return refuse(err)
		}
	}
	if g.revokes[k] == nil && len(g.revokes) >= maxRevokes {
		g.mu.Unlock()
		err := g.end(ctx, inst, permission)
		g.mu.Lock()
		if err != nil {
			return refuse(err)
		}
		rec.Reason = "revokes full: grants ended"
		return Revocation{Ended: true}, []Record{rec}, nil
	}
	if g.revokes[k] == nil {
		g.revokes[k] = map[string]uint64{}
	}
	// One writer at a time. A single floor skips failed numbers without
	// retaining a map of failed attempts for retired generations.
	g.previous = g.revokes[k][g.Node]
	r := Revocation{N: max(g.previous, g.failedNumber) + 1}
	if r.N == 0 {
		return refuse(errors.New("plugin: revoke numbers exhausted"))
	}
	g.pending = &k
	g.revokes[k][g.Node] = r.N
	err = g.keep("")
	g.pending = nil
	if err != nil {
		g.failedNumber = r.N
		if g.previous == 0 {
			delete(g.revokes[k], g.Node)
			if len(g.revokes[k]) == 0 {
				delete(g.revokes, k)
			}
		} else {
			g.revokes[k][g.Node] = g.previous
		}
		return refuse(err)
	}
	return r, []Record{rec}, nil
}

// Revocation is what a revoke took.
type Revocation struct {
	// N is this Node's number for the revoke, which a grant overriding it
	// names under Grants.Node; 0 if Ended.
	N uint64
	// Ended says the revoke table was full: no revoke was kept, and the
	// grants were ended instead, so a grant made later is not refused by
	// it.
	Ended bool
}

// dropProposals drops the proposals waiting for a grant of permission of
// instance generation gen. The caller holds g.mu.
func (g *Grants) dropProposals(instance string, gen Generation, permission string) {
	for id, p := range g.proposals {
		if p.in.Instance == instance && p.in.Generation == gen && p.in.Permission == permission {
			delete(g.proposals, id)
		}
	}
}

// retire drops the revokes of inst's ended generations, which can name
// nothing that runs. A permission the manifest stopped asking for keeps
// its revokes: its grants remain, and an update may ask for it again.
// inst is read under g.mu, which the caller holds.
func (g *Grants) retire(inst Instance) {
	for k := range g.revokes {
		if k.instance == inst.ID && (inst.Removed || k.generation != inst.Generation) {
			delete(g.revokes, k)
		}
	}
	if gen, ok := g.disabled[inst.ID]; ok && (inst.Removed || gen != inst.Generation) {
		delete(g.disabled, inst.ID)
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
	return g.keep("")
}

// end deletes the grants of permission of inst's active generation, every
// scope of it, and moves the instance's revision on in the same step, so
// a grant checked before it cannot land after it.
func (g *Grants) end(ctx context.Context, inst Instance, permission string) error {
	_, err := g.Registrar.Commit(ctx, registrar.Command{Kind: registrar.KindEnd,
		Key:      registrar.GrantPrefix(inst.ID, inst.Generation.String()) + permission + "/",
		Instance: inst.ID, Generation: inst.Generation.String(), IfRevision: inst.revision})
	return err
}

// forget retires instance's revokes once a use finds the generation it
// named ended: the instance changed. It reads the instance anew under
// g.mu, never trusting the read that found it ended.
func (g *Grants) forget(ctx context.Context, instance string) {
	if g.Authority != nil {
		return
	}
	finish := g.beginWrite()
	defer finish()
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
	_ = g.keep("")
}
