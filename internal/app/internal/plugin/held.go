package plugin

import (
	"cmp"
	"slices"
)

// Held is what a Node holds of revokes and disables it took or received,
// kept across its restarts: a restart must not forget one.
type Held struct {
	Revokes  []HeldRevoke  `json:"revokes,omitempty"`
	Disabled []HeldDisable `json:"disabled,omitempty"`
}

// HeldRevoke is the highest revoke of one permission seen from one
// origin Node.
type HeldRevoke struct {
	Instance   string     `json:"instance"`
	Generation Generation `json:"generation"`
	Permission string     `json:"permission"`
	Origin     string     `json:"origin"`
	N          uint64     `json:"n"`
}

// HeldDisable is an instance generation disabled on this Node.
type HeldDisable struct {
	Instance   string     `json:"instance"`
	Generation Generation `json:"generation"`
}

// Restore takes what an earlier run of this Node held, before any use.
func (g *Grants) Restore(h Held) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revokes, g.disabled = revokes{}, map[string]Generation{}
	for _, r := range h.Revokes {
		k := revokeKey{r.Instance, r.Generation, r.Permission}
		if g.revokes[k] == nil {
			if len(g.revokes) >= maxRevokes {
				continue
			}
			g.revokes[k] = map[string]uint64{}
		}
		g.revokes[k][r.Origin] = max(g.revokes[k][r.Origin], r.N)
	}
	for _, d := range h.Disabled {
		g.disabled[d.Instance] = d.Generation
	}
}

// keep hands what is held to Keep. The caller holds g.mu.
func (g *Grants) keep() error {
	if g.Keep == nil {
		return nil
	}
	var h Held
	for k, byOrigin := range g.revokes {
		for origin, n := range byOrigin {
			h.Revokes = append(h.Revokes, HeldRevoke{Instance: k.instance, Generation: k.generation, Permission: k.permission, Origin: origin, N: n})
		}
	}
	for id, gen := range g.disabled {
		h.Disabled = append(h.Disabled, HeldDisable{Instance: id, Generation: gen})
	}
	slices.SortFunc(h.Revokes, func(a, b HeldRevoke) int {
		return cmp.Or(cmp.Compare(a.Instance, b.Instance), cmp.Compare(a.Permission, b.Permission), cmp.Compare(a.Origin, b.Origin))
	})
	slices.SortFunc(h.Disabled, func(a, b HeldDisable) int { return cmp.Compare(a.Instance, b.Instance) })
	return g.Keep(h)
}
