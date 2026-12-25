package plugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// AppliedAuthority reads only the local applied image and durable overlay.
// Taking a restriction compares the instance revision inside the local cut.
type AppliedAuthority interface {
	DisableCoverage(instance, generation string, revision registrar.Revision) (map[string]uint64, error)
	AppliedEntry(key string) registrar.Entry
	Take(registrar.Restriction, registrar.Revision) (registrar.Restriction, error)
	Watermark(instance, generation, permission, origin string) uint64
	Restricted(instance, generation, permission string, after map[string]uint64) bool
	Policy(key string, grant, instance registrar.Revision, enforcing bool) registrar.GrantMode
}

func (g *Grants) AppliedInstance(ctx context.Context, id string) (Instance, error) {
	if g.Authority == nil {
		return loadInstance(ctx, g.Registrar, id)
	}
	return decodeInstance(g.Authority.AppliedEntry(instancePrefix + id))
}

func (g *Grants) take(in Instance, effect, permission string, by Caller) (registrar.Restriction, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return registrar.Restriction{}, err
	}
	r := registrar.Restriction{Instance: in.ID, Generation: in.Generation.String(), Effect: effect, Permission: permission, By: by.String(), Origin: g.Node, At: g.now().UnixMilli(), Op: hex.EncodeToString(id[:])}
	return g.Authority.Take(r, in.revision)
}

func (g *Grants) Purge(ctx context.Context, id string, by Caller) error {
	if g.Authority == nil {
		return registrar.ErrUnavailable
	}
	if by.Device != nil && !by.Device.permanent() || by.Device == nil && by.Token == "" {
		return ErrNotPerson
	}
	in, err := g.AppliedInstance(ctx, id)
	if err != nil {
		return err
	}
	if in.Removed {
		return ErrStaleGeneration
	}
	_, err = g.take(in, "purge", "", by)
	return err
}
