package plugin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// Use checks that instance generation gen may use permission on target
// now, under what its manifest asks of the permission now. A use of a
// permission audited at every use is answered as a record; a refusal too.
func (g *Grants) Use(ctx context.Context, instance string, gen Generation, permission string, target Target) ([]Record, error) {
	rec := Record{Kind: RecordUsed, Instance: instance, Generation: gen, Permission: permission}
	refuse := func(err error) ([]Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return []Record{rec}, err
	}
	inst, err := active(ctx, g.Registrar, instance, gen)
	if err != nil {
		return refuse(err)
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
		if err := g.usable(gr, req, target); err != nil {
			if why == ErrNotGranted || err != ErrOutOfScope {
				why = err
			}
			continue
		}
		if p.Tier != Critical && !p.EveryUse {
			return nil, nil
		}
		used := gr.record(RecordUsed)
		used.By = ""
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
	case g.revoked(gr):
		return ErrRevoked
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
