package plugin

import (
	"fmt"
	"slices"
)

// Without a manifest, the driver a person names decides what a manifest
// would: the one kind the plugin contributes, the capabilities it may
// claim, and the grants it gets at creation. Nothing is probed before the
// driver is named.

// localDriver is what a legacy driver implies for a local plugin.
type localDriver struct {
	kind Kind
	// created are granted with the plugin; optional only when the person
	// passes them.
	created, optional []string
	// caps are the capability sets a handshake may return, in any order;
	// within, if set, allows any subset of it instead. Neither allows any,
	// as agent/3's capability groups are each the agent's own.
	caps   [][]string
	within []string
	// capGrant is the grant a capability needs to be used, by capability.
	capGrant map[string]string
}

var localDrivers = map[Driver]localDriver{
	DriverAgent: {kind: KindAgent},
	// An ACP agent runs through the shipped adapter, whose capabilities
	// are these.
	DriverACP: {kind: KindAgent, within: []string{"usage", "usage-linewise", "reattach", "permission"}},
	DriverRouter: {
		kind:     KindRouter,
		optional: []string{"content.read"},
		caps:     [][]string{{}, {"content"}},
		capGrant: map[string]string{"content": "content.read"},
	},
	DriverAdmission: {
		kind:     KindAdmission,
		created:  []string{"admission.vouch"},
		optional: []string{"admission.http"},
		caps:     [][]string{{"knock"}, {"knock", "http"}},
		capGrant: map[string]string{"http": "admission.http"},
	},
	DriverProvider: {
		kind:   KindProviderPlane,
		within: []string{"dialects", "presets", "models", "catalog", "proxy", "admin_ui"},
	},
}

// LocalPlan is a local plugin as its driver implies it, before it runs.
type LocalPlan struct {
	ID     string
	Driver Driver
	Kind   Kind
	// Grants are the grants it is created with.
	Grants []string
}

// PlanLocal checks a local plugin a person names by id and driver, with
// the grants they pass (--grant), and answers what it implies. A grant the
// driver does not allow at creation is refused, never dropped.
func PlanLocal(id string, driver Driver, grants []string) (LocalPlan, error) {
	if !ValidID(id) || reservedIDs[id] || shippedIDs[id] {
		return LocalPlan{}, fmt.Errorf("local plugin: %q is not a valid unreserved id", id)
	}
	d, ok := localDrivers[driver]
	if !ok {
		return LocalPlan{}, fmt.Errorf("local plugin: driver %q needs a manifest", driver)
	}
	plan := LocalPlan{ID: id, Driver: driver, Kind: d.kind, Grants: slices.Clone(d.created)}
	for _, g := range grants {
		if !slices.Contains(d.optional, g) {
			return LocalPlan{}, fmt.Errorf("local plugin: driver %s takes no --grant %s", driver, g)
		}
		if !slices.Contains(plan.Grants, g) {
			plan.Grants = append(plan.Grants, g)
		}
	}
	return plan, nil
}

// Handshake is what a legacy plugin's initialize answered.
type Handshake struct {
	// ID is the protocol id a router or admission plugin returns; agents
	// return none, being bound to the process the host started.
	ID           string
	Name         string
	Capabilities []string
}

// CheckHandshake refuses a plugin whose handshake claims another identity
// or capabilities outside its driver's cap, and answers the capabilities
// it may use: those whose grant it holds.
func (p LocalPlan) CheckHandshake(h Handshake) ([]string, error) {
	d := localDrivers[p.Driver]
	got := slices.Clone(h.Capabilities)
	slices.Sort(got)
	if len(slices.Compact(slices.Clone(got))) != len(got) {
		return nil, fmt.Errorf("refused: capabilities %q repeat one", h.Capabilities)
	}
	switch {
	case d.within != nil:
		for _, c := range got {
			if !slices.Contains(d.within, c) {
				return nil, fmt.Errorf("refused: capability %q is outside the %s cap", c, p.Driver)
			}
		}
		return got, nil
	case d.caps == nil:
		return got, nil
	}
	if h.ID != p.ID {
		return nil, fmt.Errorf("refused: handshake id %q is not %q", h.ID, p.ID)
	}
	if !validName(h.Name) {
		return nil, fmt.Errorf("refused: name must be 1 to 128 bytes of printable UTF-8")
	}
	if !slices.ContainsFunc(d.caps, func(c []string) bool {
		c = slices.Clone(c)
		slices.Sort(c)
		return slices.Equal(c, got)
	}) {
		return nil, fmt.Errorf("refused: capabilities %q are outside the %s cap", h.Capabilities, p.Driver)
	}
	var usable []string
	for _, c := range got {
		if g, ok := d.capGrant[c]; !ok || slices.Contains(p.Grants, g) {
			usable = append(usable, c)
		}
	}
	return usable, nil
}
