package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// maxWriteTries bounds the retries of an instance write that lost a race
// with another write of the same entry.
const maxWriteTries = 3

// ErrDisableUnkept means neither store recorded the restriction.
var ErrDisableUnkept = errors.New("plugin: disabled in memory only; the disable will be lost on restart")

// ErrDisabled reports a disabled instance.
var ErrDisabled = errors.New("plugin: instance disabled")

// ErrExclusiveConflict reports that enabling an instance would conflict with
// another already-enabled instance occupying the same exclusive slot.
var ErrExclusiveConflict = errors.New("plugin: another enabled instance already holds this exclusive slot")

// Instances answers the instances the document holds, removed ones
// included, in id order.
func Instances(ctx context.Context, r registrar.Registrar) ([]Instance, error) {
	entries, err := r.List(ctx, instancePrefix)
	if err != nil {
		return nil, err
	}
	out := make([]Instance, 0, len(entries))
	for _, e := range entries {
		var in Instance
		if err := json.Unmarshal(e.Value, &in); err != nil {
			return nil, err
		}
		if instancePrefix+in.ID != e.Key || in.ID == "idle-compact" {
			continue
		}
		in.revision = e.Revision
		out = append(out, in)
	}
	return out, nil
}

// LoadInstance answers the instance id; ErrStaleGeneration if the
// document holds none.
func LoadInstance(ctx context.Context, r registrar.Registrar, id string) (Instance, error) {
	return loadInstance(ctx, r, id)
}

// SeedShipped adds to the document, enabled, each shipped plugin it does
// not hold, with a new generation, asking for what its manifest asks.
// It stands in for the import a Network's bootstrap makes.
func (g *Grants) SeedShipped(ctx context.Context) error {
	ms, err := Shipped()
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(ms))
	for id := range ms {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if err := g.SeedInstance(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// SeedInstance adds a newly shipped plugin without replacing an existing
// generation, including a disabled or removed one.
func (g *Grants) SeedInstance(ctx context.Context, id string) error {
	r := g.Registrar
	ms, err := Shipped()
	if err != nil {
		return err
	}
	e, err := r.Get(ctx, instancePrefix+id)
	if err != nil {
		return err
	}
	if e.Revision != (registrar.Revision{}) {
		return nil
	}
	in := Instance{ID: id, Generation: NewGeneration(), Permissions: ms[id].Permissions}
	// Carry a prior opt-out across the shipped policy rename, including
	// a restriction that has only reached the local overlay.
	if _, policy := ms[id].Contributes[KindCompactPolicy]; policy {
		old, err := loadInstance(ctx, r, "idle-compact")
		if err != nil && !errors.Is(err, ErrStaleGeneration) {
			return err
		}
		if err == nil {
			in.Disabled = old.Disabled || old.Removed || g.DisabledHere(old)
		}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	_, err = r.Commit(ctx, registrar.Command{Kind: registrar.KindInstance, Key: instancePrefix + id, Value: b,
		Instance: id, Generation: in.Generation.String()})
	if err != nil && !errors.Is(err, registrar.ErrConflict) {
		return err
	}
	return nil
}

// Enabled answers instance id if it may run on this Node now: its
// active generation, enabled in the document and not disabled here.
func (g *Grants) Enabled(ctx context.Context, id string) (Instance, error) {
	in, err := g.AppliedInstance(ctx, id)
	if err != nil {
		return Instance{}, err
	}
	if in.Removed {
		return Instance{}, ErrStaleGeneration
	}
	g.mu.Lock()
	here := g.disabledHere(in)
	g.mu.Unlock()
	if in.Disabled || here {
		return in, ErrDisabled
	}
	return in, nil
}

// Enable is a person enabling instance id. It widens: it is committed
// only from a Node holding the current document, and lifts the disable
// taken here.
func (g *Grants) Enable(ctx context.Context, id string, by Caller) ([]Record, error) {
	rec := Record{Kind: RecordEnabled, Instance: id, By: by.String()}
	refuse := func(err error) ([]Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return []Record{rec}, err
	}
	if err := canAct(by); err != nil {
		return refuse(err)
	}
	if !g.Registrar.Fresh() {
		return refuse(registrar.ErrUnavailable)
	}
	finish := g.beginWrite()
	defer finish()
	in, err := loadInstance(ctx, g.Registrar, id)
	rec.Generation = in.Generation
	if err != nil {
		return refuse(err)
	}
	if kind := in.Kind(); IsExclusiveKind(kind) {
		all, err := Instances(ctx, g.Registrar)
		if err != nil {
			return refuse(err)
		}
		for _, other := range all {
			if other.ID == id || other.Removed || other.Disabled || other.Kind() != kind {
				continue
			}
			g.mu.Lock()
			otherDisabledHere := g.disabledHere(other)
			g.mu.Unlock()
			if !otherDisabledHere {
				return refuse(ErrExclusiveConflict)
			}
		}
	}
	if g.Authority != nil {
		in.EnabledAfter, err = g.Authority.DisableCoverage(id, in.Generation.String(), in.revision)
		if err != nil {
			return refuse(err)
		}
		in.Disabled = false
		value, err := json.Marshal(in)
		if err != nil {
			return refuse(err)
		}
		_, err = g.Registrar.Commit(ctx, registrar.Command{Kind: registrar.KindInstance, Key: instancePrefix + id, IfRevision: in.revision, Value: value, Instance: id, Generation: in.Generation.String()})
		if err != nil {
			return refuse(err)
		}
		return []Record{rec}, nil
	}
	g.mu.Lock()
	if g.disabledHere(in) {
		// A committed disable still fences the generation until the
		// document is enabled. A local-only disable ends at this write.
		if err := g.keep(id); err != nil {
			g.mu.Unlock()
			return refuse(err)
		}
		delete(g.disabled, id)
	}
	g.mu.Unlock()
	if _, err = g.setDisabled(ctx, id, false); err != nil {
		return refuse(err)
	}
	return []Record{rec}, nil
}

// Disabling is what a disable took.
type Disabling struct {
	// Committed says the document holds it too; if not, it holds on this
	// Node alone, and the write's error is in Err.
	Committed bool
	Err       error
	// Unkept is why the disable, taken, could not be kept across a
	// restart of this Node.
	Unkept error
}

// Disable is a person or a token disabling instance id: it stops on this
// Node at once, as a revoke does, whatever the document says, and the
// disable is then written to the document. ErrDisableUnkept leaves the local fence in place.
func (g *Grants) Disable(ctx context.Context, id string, by Caller) (Disabling, []Record, error) {
	rec := Record{Kind: RecordDisabled, Instance: id, By: by.String()}
	refuse := func(err error) (Disabling, []Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return Disabling{}, []Record{rec}, err
	}
	if by.Device != nil && !by.Device.permanent() || by.Device == nil && by.Token == "" {
		return refuse(ErrNotPerson)
	}
	if g.Authority != nil {
		in, err := g.AppliedInstance(ctx, id)
		if err != nil {
			return refuse(err)
		}
		if in.Removed {
			return refuse(ErrStaleGeneration)
		}
		rec.Generation = in.Generation
		if _, err := g.take(in, "disable", "", by); err != nil {
			return refuse(err)
		}
		return Disabling{}, []Record{rec}, nil
	}
	finish := g.beginWrite()
	defer finish()
	in, err := loadInstance(ctx, g.Registrar, id)
	if err == nil && in.Removed {
		err = ErrStaleGeneration
	}
	if err != nil {
		return refuse(err)
	}
	rec.Generation = in.Generation
	g.mu.Lock()
	if g.disabled == nil {
		g.disabled = map[string]Generation{}
	}
	g.disabled[id] = in.Generation
	var d Disabling
	if d.Unkept = g.keep(""); d.Unkept != nil {
		rec.Reason = "local restriction store unavailable"
	}
	g.mu.Unlock()
	if _, d.Err = g.setDisabled(ctx, id, true); d.Err != nil {
		rec.Reason = strings.TrimPrefix(rec.Reason+"; not written to the document: "+d.Err.Error(), "; ")
		if d.Unkept != nil {
			return d, []Record{rec}, ErrDisableUnkept
		}
		return d, []Record{rec}, nil
	}
	d.Committed = true
	return d, []Record{rec}, nil
}

// setDisabled writes instance id's entry disabled or not, unchanged
// otherwise, read again if another write of it came first.
func (g *Grants) setDisabled(ctx context.Context, id string, disabled bool) (Instance, error) {
	var err error
	for range maxWriteTries {
		var in Instance
		in, err = loadInstance(ctx, g.Registrar, id)
		if err != nil {
			return in, err
		}
		if in.Removed {
			return in, ErrStaleGeneration
		}
		if in.Disabled == disabled {
			return in, nil
		}
		in.Disabled = disabled
		var b []byte
		if b, err = json.Marshal(in); err != nil {
			return in, err
		}
		_, err = g.Registrar.Commit(ctx, registrar.Command{Kind: registrar.KindInstance, Key: instancePrefix + id, IfRevision: in.revision,
			Value: b, Instance: id, Generation: in.Generation.String()})
		if !errors.Is(err, registrar.ErrConflict) {
			return in, err
		}
	}
	return Instance{}, err
}

// Kind answers what an instance contributes, by its recorded kind or shipped
// manifest; "" if neither is set.
func (in Instance) Kind() Kind {
	if in.ContributionKind != "" {
		return in.ContributionKind
	}
	return in.Manifest().Kind()
}

func (m *Manifest) Kind() Kind {
	if m == nil {
		return ""
	}
	for _, k := range []Kind{KindAgent, KindRouter, KindCompactPolicy, KindAdmission, KindApprovals, KindNoticePolicy, KindConsensus, KindProviderPlane} {
		if _, ok := m.Contributes[k]; ok {
			return k
		}
	}
	return ""
}

// disabledHere reports whether in's generation was disabled on this Node.
// The caller holds g.mu.
func (g *Grants) disabledHere(in Instance) bool {
	if g.Authority != nil && g.Authority.Restricted(in.ID, in.Generation.String(), "", nil) {
		return true
	}
	gen, ok := g.disabled[in.ID]
	return ok && gen == in.Generation
}

// Manifest answers the instance's shipped manifest; nil if it is not
// shipped.
func (in Instance) Manifest() *Manifest {
	ms, err := Shipped()
	if err != nil {
		return nil
	}
	return ms[in.ID]
}
