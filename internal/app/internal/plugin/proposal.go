package plugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

const (
	// maxProposals bounds the critical grants waiting for confirmation.
	maxProposals = 64
	// proposalLife is how long one waits for its confirmation.
	proposalLife = 10 * time.Minute
)

// ErrNoProposal is a confirmation of a proposal that does not wait: never
// made, already confirmed, expired or dropped.
var ErrNoProposal = errors.New("plugin: no such proposal waiting")

// proposal is one critical grant asked for and not yet confirmed. It
// names everything the grant will be; a change to any of it is another
// proposal.
type proposal struct {
	in      GrantInput
	by      string
	expires time.Time
}

type proposals map[string]proposal

// propose keeps in as a proposal, dropping the oldest past the bound.
func (g *Grants) propose(in GrantInput, by Caller) string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.proposals == nil {
		g.proposals = proposals{}
	}
	var oldest string
	for k, p := range g.proposals {
		if now.After(p.expires) {
			delete(g.proposals, k)
		} else if oldest == "" || p.expires.Before(g.proposals[oldest].expires) {
			oldest = k
		}
	}
	if len(g.proposals) >= maxProposals {
		delete(g.proposals, oldest)
	}
	in.Typed = ""
	g.proposals[id] = proposal{in: in, by: by.String(), expires: now.Add(proposalLife)}
	return id
}

// Confirmation is a person confirming a critical proposal on a device:
// the instance id typed, and permanence typed again if it was asked for.
type Confirmation struct {
	Proposal  string
	Typed     string
	Permanent bool
}

// Confirm commits a critical proposal confirmed on device by, any
// permanent device, the Node's command line included. The proposal is
// used up whatever the outcome but a refusal of the device.
func (g *Grants) Confirm(ctx context.Context, c Confirmation, by Device) ([]Record, error) {
	caller := Caller{Device: &by}
	ok := canAct(caller) == nil
	g.mu.Lock()
	p, found := g.proposals[c.Proposal]
	if found && ok {
		delete(g.proposals, c.Proposal)
	}
	g.mu.Unlock()
	if !found || g.now().After(p.expires) {
		return []Record{{Kind: RecordRefused, By: by.Key, Reason: ErrNoProposal.Error()}}, ErrNoProposal
	}
	in := p.in
	if !ok {
		return []Record{refused(in, caller, ErrNotPerson)}, ErrNotPerson
	}
	if c.Typed != in.Instance || c.Permanent != in.Permanent {
		return []Record{refused(in, caller, ErrConfirmation)}, ErrConfirmation
	}
	perm, err := g.check(ctx, in)
	if err != nil {
		return []Record{refused(in, caller, err)}, err
	}
	gr := Grant{Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Scope: in.Scope, Tier: perm.Tier,
		MaxAgeMs: in.MaxAge.Milliseconds(), GrantedBy: by.Key, After: in.After, Proposal: c.Proposal}
	if !in.Permanent {
		life := criticalExpiry
		if in.For != 0 {
			life = in.For
		}
		gr.ExpiresMs = g.now().Add(life).UnixMilli()
	}
	if err := g.commit(ctx, gr); err != nil {
		return nil, err
	}
	return []Record{{Kind: RecordGranted, Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Tier: perm.Tier, Scope: in.Scope, By: by.Key, Reason: c.Proposal}}, nil
}
