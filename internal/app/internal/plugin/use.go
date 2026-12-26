package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// Use checks that instance generation gen may use permission on target
// now, under what its manifest asks of the permission now. A use of a
// permission audited at every use is answered as a record; a refusal too.
func (g *Grants) Use(ctx context.Context, instance string, gen Generation, permission string, target Target) ([]Record, error) {
	rec := Record{Kind: RecordUsed, Instance: instance, Generation: gen, Permission: permission, By: ByPlugin}
	refuse := func(err error) ([]Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return []Record{rec}, err
	}
	inst, err := active(ctx, g.Registrar, instance, gen)
	if errors.Is(err, ErrStaleGeneration) {
		g.forget(ctx, instance)
	}
	if err != nil {
		return refuse(err)
	}
	if inst.Disabled {
		return refuse(ErrDisabled)
	}
	p, ok := permissions[permission]
	if !ok || !p.Offered {
		return refuse(ErrNotOffered)
	}
	rec.Tier = p.Tier
	req, ok := inst.request(permission)
	if !ok {
		return refuse(ErrNotAsked)
	}
	entries, err := g.Registrar.List(ctx, registrar.GrantPrefix(instance, gen.String())+permission+"/")
	if err != nil {
		return nil, err
	}
	why := ErrNotGranted
	for _, e := range entries {
		var gr Grant
		if err := json.Unmarshal(e.Value, &gr); err != nil {
			return nil, err
		}
		// A grant is what its key says, never another's bytes under it.
		if gr.Instance != instance || gr.Generation != gen || gr.Permission != permission || gr.key() != e.Key {
			continue
		}
		err := g.usable(gr, req, target)
		if err == nil {
			err = g.current(ctx, inst, gr, e.Revision)
		}
		if err != nil {
			if why == ErrNotGranted || err != ErrOutOfScope {
				why = err
			}
			continue
		}
		if p.Tier != Critical && !p.EveryUse {
			return nil, nil
		}
		used := gr.record(RecordUsed)
		used.By = ByPlugin
		return []Record{used}, nil
	}
	return refuse(why)
}

// usable reports why gr does not let its permission be used on target
// now, nil if it does.
func (g *Grants) usable(gr Grant, req Request, target Target) error {
	switch {
	case !gr.Scope.covers(target):
		return ErrOutOfScope
	case !sameConstraints(gr.Constraints, req.Constraints):
		return ErrNotAsked
	case !within(gr.Constraints, target.Asks):
		return ErrOutOfConstraint
	case gr.ExpiresMs != 0 && g.now().UnixMilli() >= gr.ExpiresMs:
		return ErrExpired
	}
	if gr.MaxAgeMs != 0 {
		age, ok := g.Registrar.StampAge()
		if !ok || age > time.Duration(gr.MaxAgeMs)*time.Millisecond {
			return ErrTooStale
		}
	}
	return nil
}

// current checks gr against the revokes held, under the lock that
// retires them, with the instance still as Use read it: a reinstall since
// could have retired the revoke that refuses gr.
func (g *Grants) current(ctx context.Context, inst Instance, gr Grant, rev registrar.Revision) error {
	if g.Authority != nil {
		if g.Authority.Policy(gr.key(), rev, inst.revision, false) != registrar.Allowed {
			return ErrRevoked
		}
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now, err := loadInstance(ctx, g.Registrar, inst.ID)
	switch {
	case errors.Is(err, ErrStaleGeneration):
		return ErrNotGranted
	case err != nil:
		return err
	case now.revision != inst.revision:
		return ErrNotGranted
	case g.revoked(gr):
		return ErrRevoked
	case g.disabledHere(inst):
		return ErrDisabled
	}
	return nil
}

// within reports whether asks stays inside every constraint, each a list
// of the values a use may ask for. A constraint that is not one allows
// nothing.
func within(constraints map[string]json.RawMessage, asks map[string]string) bool {
	for name, raw := range constraints {
		var allowed []string
		if json.Unmarshal(raw, &allowed) != nil {
			return false
		}
		v, ok := asks[name]
		if !ok || !slices.Contains(allowed, v) {
			return false
		}
	}
	return true
}
