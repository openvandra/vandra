package plugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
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
// names everything the grant will be, the manifest's constraints
// included; a change to any of it is another proposal.
type proposal struct {
	confirming  bool
	in          GrantInput
	constraints map[string]json.RawMessage
	by          string
	expires     time.Time
	// revision is the instance entry's when the proposal was checked: a
	// confirmation lands only if the instance has not changed since.
	revision registrar.Revision
}

type proposals map[string]proposal

// propose keeps in as a proposal, dropping the oldest past the bound.
func (g *Grants) propose(in GrantInput, c checked, by Caller) string {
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
		if !now.Before(p.expires) {
			delete(g.proposals, k)
		} else if oldest == "" || p.expires.Before(g.proposals[oldest].expires) {
			oldest = k
		}
	}
	if len(g.proposals) >= maxProposals {
		delete(g.proposals, oldest)
	}
	in.Typed = ""
	in.After = maps.Clone(in.After)
	g.proposals[id] = proposal{in: in, constraints: c.req.Constraints, by: by.String(), expires: now.Add(proposalLife), revision: c.revision}
	return id
}

// Confirmation is a person confirming a critical proposal on a device:
// the instance id typed, and permanence typed again if it was asked for.
type Confirmation struct {
	Expected  *GrantInput
	Proposal  string
	Typed     string
	Permanent bool
}

// Confirm commits a critical proposal confirmed on device by, any
// permanent device, the Node's command line included. The proposal is
// consumed on validation failure or success. Storage failures can retry.
func (g *Grants) Confirm(ctx context.Context, c Confirmation, by Device) ([]Record, error) {
	caller := Caller{Device: &by}
	ok := canAct(caller) == nil
	g.mu.Lock()
	p, found := g.proposals[c.Proposal]
	found = found && !p.confirming
	retry := false
	if found && ok {
		p.confirming = true
		g.proposals[c.Proposal] = p
		defer func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			// Never resurrect a proposal revoked or evicted while committing.
			if _, present := g.proposals[c.Proposal]; retry && present {
				p.confirming = false
				g.proposals[c.Proposal] = p
			} else {
				delete(g.proposals, c.Proposal)
			}
		}()
	}
	g.mu.Unlock()
	if !found || !g.now().Before(p.expires) {
		return []Record{{Kind: RecordRefused, By: by.Key, Proposal: c.Proposal, Reason: ErrNoProposal.Error()}}, ErrNoProposal
	}
	in := p.in
	refuse := func(err error) ([]Record, error) {
		r := refused(in, caller, err)
		r.Proposal = c.Proposal
		return []Record{r}, err
	}
	if !ok {
		return refuse(ErrNotPerson)
	}
	if e := c.Expected; e != nil && (e.Instance != in.Instance || e.Generation != in.Generation ||
		e.Permission != in.Permission || e.Scope != in.Scope || e.For != in.For ||
		e.MaxAge != in.MaxAge || !maps.Equal(e.After, in.After)) {
		return refuse(ErrConfirmation)
	}
	if c.Typed != in.Instance || c.Permanent != in.Permanent {
		return refuse(ErrConfirmation)
	}
	ck, err := g.check(ctx, in)
	if err != nil {
		return refuse(err)
	}
	if !sameConstraints(ck.req.Constraints, p.constraints) {
		return refuse(fmt.Errorf("%w: the manifest's constraints changed since the proposal", ErrNotAsked))
	}
	gr := Grant{Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Scope: in.Scope, Tier: ck.perm.Tier,
		Constraints: p.constraints, MaxAgeMs: in.MaxAge.Milliseconds(), Permanent: in.Permanent, GrantedBy: by.Key, After: in.After, Proposal: c.Proposal}
	if !in.Permanent {
		life := criticalExpiry
		if in.For != 0 {
			life = in.For
		}
		gr.ExpiresMs = g.now().Add(life).UnixMilli()
	}
	if err := g.commit(ctx, gr, p.revision); err != nil {
		retry = !errors.Is(err, registrar.ErrStaleGeneration) && !errors.Is(err, registrar.ErrStaleInstance)
		return refuse(err)
	}
	return []Record{gr.record(RecordGranted)}, nil
}
