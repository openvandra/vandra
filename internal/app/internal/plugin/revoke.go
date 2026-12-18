package plugin

import (
	"context"
	"errors"
)

// maxRevokes bounds the permissions this Node holds revokes of: revokes
// are kept only for known permissions of active generations.
const maxRevokes = 4096

var (
	ErrUnknownPermission = errors.New("plugin: no such permission")
	ErrRevokesFull       = errors.New("plugin: too many revoked permissions held")
)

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
	if _, err := active(ctx, g.Registrar, instance, gen); err != nil {
		return refuse(err)
	}
	if g.revokes == nil {
		g.revokes = revokes{}
	}
	// The revokes of an ended generation can name nothing that runs.
	for k := range g.revokes {
		if k.instance == instance && k.generation != gen {
			delete(g.revokes, k)
		}
	}
	k := revokeKey{instance, gen, permission}
	if g.revokes[k] == nil {
		if len(g.revokes) >= maxRevokes {
			return refuse(ErrRevokesFull)
		}
		g.revokes[k] = map[string]uint64{}
	}
	g.revokes[k][g.Node]++
	return g.revokes[k][g.Node], []Record{rec}, nil
}
