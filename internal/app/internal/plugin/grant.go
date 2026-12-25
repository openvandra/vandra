package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const (
	// criticalExpiry is a critical grant's longest life unless the person
	// types that it is permanent, and its life if they name none.
	criticalExpiry = 24 * time.Hour
	maxStaleAge    = 24 * time.Hour
)

var (
	ErrNotOffered = errors.New("plugin: permission not offered")
	ErrNotAsked   = errors.New("plugin: the manifest does not ask for this permission")
	// ErrConfirmation is a grant whose typed confirmation is missing or
	// does not match.
	ErrConfirmation = errors.New("plugin: type the instance id to confirm")
	// ErrAfter is a grant naming revokes this Node has not seen.
	ErrAfter      = errors.New("plugin: the grant supersedes revokes not taken")
	ErrNotGranted = errors.New("plugin: permission not granted")
	ErrRevoked    = errors.New("plugin: permission revoked")
	ErrExpired    = errors.New("plugin: grant expired")
	ErrOutOfScope = errors.New("plugin: outside the grant's scope")
	// ErrOutOfConstraint is a use asking for what the grant's constraints
	// do not list.
	ErrOutOfConstraint = errors.New("plugin: outside the grant's constraints")
	// ErrTooStale is a stale permission used past its max_age since the
	// newest freshness stamp, or with none.
	ErrTooStale = errors.New("plugin: the Network's policy is older than the grant's max_age")
)

// Grant is one permission granted to one instance generation, in one
// scope.
type Grant struct {
	Instance   string     `json:"instance"`
	Generation Generation `json:"generation"`
	Permission string     `json:"permission"`
	Scope      Scope      `json:"scope"`
	Tier       Tier       `json:"tier"`
	// Constraints are the manifest's when it was granted: a use under
	// other ones is refused.
	Constraints map[string]json.RawMessage `json:"constraints,omitempty"`
	// MaxAgeMs bounds a stale grant (allow_stale, vouch_stale).
	MaxAgeMs int64 `json:"max_age_ms,omitempty"`
	// ExpiresMs is when it ends; 0 never.
	ExpiresMs int64  `json:"expires_ms,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
	GrantedBy string `json:"granted_by"`
	// After is, by origin Node, the highest revoke of this permission the
	// person was shown: the grant supersedes those, never a later one.
	After map[string]uint64 `json:"after,omitempty"`
	// Proposal is the critical proposal it was confirmed from.
	Proposal string `json:"proposal,omitempty"`
}

func (gr Grant) key() string {
	return registrar.GrantPrefix(gr.Instance, gr.Generation.String()) + gr.Permission + "/" + gr.Scope.Kind + "/" + gr.Scope.ID
}

// GrantInput is a person's grant command.
type GrantInput struct {
	Instance   string
	Generation Generation
	Permission string
	Scope      Scope
	// For is an elevated grant's optional life, or a critical grant's
	// instead of a day, never longer.
	For time.Duration
	// Permanent asks for a critical grant without expiry.
	Permanent bool
	MaxAge    time.Duration
	// After names, by origin Node, the revokes the person was shown and
	// supersedes.
	After map[string]uint64
	// Typed is what the person typed to confirm an elevated grant.
	Typed string
}

// Grants grants, revokes and checks plugin permissions.
//
// A revoke takes effect on this Node at once and is kept here; a grant
// overrides it only if it names it. What is held is handed to Keep each
// time it changes, until the restrictions' records replace it.
type Grants struct {
	Authority AppliedAuthority
	Registrar registrar.Registrar
	// Node is this Node's id, the origin of the revokes it takes.
	Node string
	Now  func() time.Time
	// Keep, if set, keeps what the Node holds of revokes and disables
	// across its restarts. Only one write runs at a time.
	Keep func(Held) error

	mu                     sync.Mutex
	saving                 chan struct{}
	revokes                revokes
	pending                *revokeKey
	previous, failedNumber uint64
	proposals              proposals
	// disabled are the generations disabled here, by instance: stopped at
	// once, whatever the document says yet.
	disabled map[string]Generation
}

func (g *Grants) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// checked is a grant input as checked: its permission, what the
// manifest asks of it, and the instance revision that manifest is at.
type checked struct {
	perm     Permission
	req      Request
	revision registrar.Revision
}

// check validates a grant input against the catalogue, the instance's
// manifest and the revokes seen, as of now.
func (g *Grants) check(ctx context.Context, in GrantInput) (checked, error) {
	p, ok := permissions[in.Permission]
	c := checked{perm: p}
	if !ok || !p.Offered {
		return c, ErrNotOffered
	}
	if err := in.Scope.Validate(); err != nil {
		return c, err
	}
	if p.MaxAge != (in.MaxAge != 0) || in.MaxAge < 0 || (in.MaxAge > 0 && in.MaxAge < time.Millisecond) || in.MaxAge > maxStaleAge {
		return c, fmt.Errorf("plugin: %s takes max_age, 1 ms up to a day, and only it does", in.Permission)
	}
	if err := checkLife(p.Tier, in); err != nil {
		return c, err
	}
	inst, err := active(ctx, g.Registrar, in.Instance, in.Generation)
	if err != nil {
		return c, err
	}
	c.revision = inst.revision
	if c.req, ok = inst.request(in.Permission); !ok {
		return c, ErrNotAsked
	}
	if err := g.seen(in); err != nil {
		return c, err
	}
	// Granting widens: only a Node holding the current document may.
	if !g.Registrar.Fresh() {
		return c, registrar.ErrUnavailable
	}
	return c, nil
}

// checkLife checks the expiry asked for: none for a standard grant, an
// optional one for an elevated grant, and for a critical grant a day at
// most unless the person typed that it is permanent.
func checkLife(t Tier, in GrantInput) error {
	switch {
	case in.For < 0, in.For > 0 && in.For < time.Millisecond:
	case in.For != 0 && t == Standard:
	case in.Permanent && (t != Critical || in.For != 0):
	case t == Critical && in.For > criticalExpiry:
	default:
		return nil
	}
	return fmt.Errorf("plugin: no such expiry for a %s grant", t)
}

func refused(in GrantInput, by Caller, err error) Record {
	return Record{Kind: RecordRefused, Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Scope: in.Scope, By: by.String(), Reason: err.Error()}
}

// Grant takes a person's grant. A standard or elevated grant is
// committed; a critical one becomes a proposal, answered with its id, to
// be confirmed with the instance id typed. Its records are to be audited,
// refusals included.
func (g *Grants) Grant(ctx context.Context, in GrantInput, by Caller) (string, []Record, error) {
	if err := canAct(by); err != nil {
		return "", []Record{refused(in, by, err)}, err
	}
	c, err := g.check(ctx, in)
	if err != nil {
		return "", []Record{refused(in, by, err)}, err
	}
	p := c.perm
	switch p.Tier {
	case Standard:
	case Elevated:
		if in.Typed != in.Instance {
			return "", []Record{refused(in, by, ErrConfirmation)}, ErrConfirmation
		}
	case Critical:
		id := g.propose(in, c, by)
		rec := Record{Kind: RecordProposed, Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Tier: p.Tier, Scope: in.Scope,
			By: by.String(), Permanent: in.Permanent, MaxAge: in.MaxAge, Proposal: id}
		return id, []Record{rec}, nil
	}
	gr := Grant{Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Scope: in.Scope, Tier: p.Tier,
		Constraints: c.req.Constraints, MaxAgeMs: in.MaxAge.Milliseconds(), GrantedBy: by.String(), After: in.After}
	if in.For != 0 {
		gr.ExpiresMs = g.now().Add(in.For).UnixMilli()
	}
	if err := g.commit(ctx, gr, c.revision); err != nil {
		return "", []Record{refused(in, by, err)}, err
	}
	return "", []Record{gr.record(RecordGranted)}, nil
}

// commit writes gr; the registrar refuses it if its generation is no
// longer the instance's active one, or the instance has changed since
// revision, when it applies it.
func (g *Grants) commit(ctx context.Context, gr Grant, revision registrar.Revision) error {
	if g.Authority != nil && g.Authority.Restricted(gr.Instance, gr.Generation.String(), gr.Permission, gr.After) {
		return ErrRevoked
	}
	b, err := json.Marshal(gr)
	if err != nil {
		return err
	}
	_, err = g.Registrar.Commit(ctx, registrar.Command{Kind: registrar.KindGrant, Key: gr.key(), Value: b,
		Instance: gr.Instance, Generation: gr.Generation.String(), IfRevision: revision})
	return err
}

// GrantedRecord lets the local store audit the exact grant it persists.
func (gr Grant) GrantedRecord() Record { return gr.record(RecordGranted) }

func (gr Grant) record(kind RecordKind) Record {
	r := Record{Kind: kind, Instance: gr.Instance, Generation: gr.Generation, Permission: gr.Permission, Tier: gr.Tier, Scope: gr.Scope,
		By: gr.GrantedBy, Permanent: gr.Permanent, MaxAge: time.Duration(gr.MaxAgeMs) * time.Millisecond, Proposal: gr.Proposal}
	if gr.ExpiresMs != 0 {
		r.Expires = time.UnixMilli(gr.ExpiresMs)
	}
	return r
}
