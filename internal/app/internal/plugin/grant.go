package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

const (
	grantPrefix = "grant/"
	// criticalExpiry is a critical grant's life unless the person types
	// that it is permanent.
	criticalExpiry = 24 * time.Hour
	maxStaleAge    = 24 * time.Hour
)

var (
	ErrNotOffered = errors.New("plugin: permission not offered")
	ErrNotAsked   = errors.New("plugin: the manifest does not ask for this permission")
	// ErrConfirmation is a grant whose typed confirmation is missing or
	// does not match.
	ErrConfirmation = errors.New("plugin: type the instance id to confirm")
	ErrNotGranted   = errors.New("plugin: permission not granted")
	ErrRevoked      = errors.New("plugin: permission revoked")
	ErrExpired      = errors.New("plugin: grant expired")
	ErrOutOfScope   = errors.New("plugin: outside the grant's scope")
)

// Grant is one permission granted to one instance generation.
type Grant struct {
	Instance   string     `json:"instance"`
	Generation Generation `json:"generation"`
	Permission string     `json:"permission"`
	Scope      Scope      `json:"scope"`
	Tier       Tier       `json:"tier"`
	// MaxAgeMs bounds a stale grant (allow_stale, vouch_stale).
	MaxAgeMs int64 `json:"max_age_ms,omitempty"`
	// ExpiresMs is when it ends as a revoke; 0 never.
	ExpiresMs int64  `json:"expires_ms,omitempty"`
	GrantedBy string `json:"granted_by"`
	// After is the highest revoke of this permission the person was shown:
	// the grant supersedes those, never a later one.
	After uint64 `json:"after,omitempty"`
	// Proposal is the critical proposal it was confirmed from.
	Proposal string `json:"proposal,omitempty"`
}

func grantKey(instance, permission string) string {
	return grantPrefix + instance + "/" + permission
}

// GrantInput is a person's grant command.
type GrantInput struct {
	Instance   string
	Generation Generation
	Permission string
	Scope      Scope
	// For is an elevated grant's optional life, or a critical grant's
	// instead of a day.
	For time.Duration
	// Permanent asks for a critical grant without expiry.
	Permanent bool
	MaxAge    time.Duration
	// After names the revokes the person was shown and supersedes.
	After uint64
	// Typed is what the person typed to confirm an elevated grant.
	Typed string
}

// revokeKey names the revokes of one permission of one generation.
type revokeKey struct {
	instance   string
	generation Generation
	permission string
}

// Grants grants, revokes and checks plugin permissions.
//
// A revoke takes effect on this Node at once and is kept here; a grant
// overrides it only if it names it. The Network-wide records of revokes
// are the restrictions', which replace the local record here.
type Grants struct {
	Registrar registrar.Registrar
	Now       func() time.Time

	mu        sync.Mutex
	revokes   map[revokeKey]uint64
	proposals proposals
}

func (g *Grants) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// check validates a grant input against the catalogue and the instance,
// as of now.
func (g *Grants) check(ctx context.Context, in GrantInput) (Permission, error) {
	p, ok := permissions[in.Permission]
	if !ok || !p.Offered {
		return p, ErrNotOffered
	}
	if err := in.Scope.check(); err != nil {
		return p, err
	}
	if p.MaxAge != (in.MaxAge != 0) || in.MaxAge < 0 || in.MaxAge > maxStaleAge {
		return p, fmt.Errorf("plugin: %s takes max_age, up to a day, and only it does", in.Permission)
	}
	if in.For < 0 || (in.For != 0 && p.Tier == Standard) || (in.Permanent && p.Tier != Critical) || (in.Permanent && in.For != 0) {
		return p, fmt.Errorf("plugin: no such expiry for a %s grant", p.Tier)
	}
	inst, err := active(ctx, g.Registrar, in.Instance, in.Generation)
	if err != nil {
		return p, err
	}
	if !inst.requests(in.Permission) {
		return p, ErrNotAsked
	}
	// Granting widens: only a Node holding the current document may.
	if !g.Registrar.Fresh() {
		return p, registrar.ErrUnavailable
	}
	return p, nil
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
	p, err := g.check(ctx, in)
	if err != nil {
		return "", []Record{refused(in, by, err)}, err
	}
	switch p.Tier {
	case Standard:
	case Elevated:
		if in.Typed != in.Instance {
			return "", []Record{refused(in, by, ErrConfirmation)}, ErrConfirmation
		}
	case Critical:
		id := g.propose(in, by)
		return id, []Record{{Kind: RecordProposed, Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Tier: p.Tier, Scope: in.Scope, By: by.String(), Reason: id}}, nil
	}
	gr := Grant{Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Scope: in.Scope, Tier: p.Tier,
		MaxAgeMs: in.MaxAge.Milliseconds(), GrantedBy: by.String(), After: in.After}
	if in.For != 0 {
		gr.ExpiresMs = g.now().Add(in.For).UnixMilli()
	}
	if err := g.commit(ctx, gr); err != nil {
		return "", nil, err
	}
	return "", []Record{{Kind: RecordGranted, Instance: in.Instance, Generation: in.Generation, Permission: in.Permission, Tier: p.Tier, Scope: in.Scope, By: by.String()}}, nil
}

func (g *Grants) commit(ctx context.Context, gr Grant) error {
	key := grantKey(gr.Instance, gr.Permission)
	e, err := g.Registrar.Get(ctx, key)
	if err != nil {
		return err
	}
	b, err := json.Marshal(gr)
	if err != nil {
		return err
	}
	_, err = g.Registrar.Commit(ctx, key, e.Revision, b)
	return err
}

// Revoke takes a revoke of one permission of the active generation, at
// once on this Node: every later use is refused, and only a grant naming
// it overrides it. It answers the revoke's number, which such a grant
// names. A person or a token (whose level the API checked) may revoke.
func (g *Grants) Revoke(ctx context.Context, instance string, gen Generation, permission string, by Caller) (uint64, []Record, error) {
	rec := Record{Kind: RecordRevoked, Instance: instance, Generation: gen, Permission: permission, By: by.String()}
	if by.Device != nil && !by.Device.permanent() || by.Device == nil && by.Token == "" {
		rec.Kind, rec.Reason = RecordRefused, ErrNotPerson.Error()
		return 0, []Record{rec}, ErrNotPerson
	}
	if _, err := active(ctx, g.Registrar, instance, gen); err != nil {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return 0, []Record{rec}, err
	}
	g.mu.Lock()
	if g.revokes == nil {
		g.revokes = map[revokeKey]uint64{}
	}
	k := revokeKey{instance, gen, permission}
	g.revokes[k]++
	n := g.revokes[k]
	g.mu.Unlock()
	return n, []Record{rec}, nil
}

// Use checks that instance generation gen may use permission on target
// now. Every use of a critical grant is answered as a record to audit; a
// refusal too.
func (g *Grants) Use(ctx context.Context, instance string, gen Generation, permission string, target Target) ([]Record, error) {
	rec := Record{Kind: RecordUsed, Instance: instance, Generation: gen, Permission: permission}
	refuse := func(err error) ([]Record, error) {
		rec.Kind, rec.Reason = RecordRefused, err.Error()
		return []Record{rec}, err
	}
	if _, err := active(ctx, g.Registrar, instance, gen); err != nil {
		return refuse(err)
	}
	e, err := g.Registrar.Get(ctx, grantKey(instance, permission))
	if err != nil {
		return nil, err
	}
	if e.Revision == 0 {
		return refuse(ErrNotGranted)
	}
	var gr Grant
	if err := json.Unmarshal(e.Value, &gr); err != nil {
		return nil, err
	}
	rec.Tier, rec.Scope = gr.Tier, gr.Scope
	if gr.Generation != gen {
		return refuse(ErrNotGranted)
	}
	g.mu.Lock()
	revoked := g.revokes[revokeKey{instance, gen, permission}]
	g.mu.Unlock()
	if revoked > gr.After {
		return refuse(ErrRevoked)
	}
	if gr.ExpiresMs != 0 && g.now().UnixMilli() >= gr.ExpiresMs {
		return refuse(ErrExpired)
	}
	if !gr.Scope.covers(target) {
		return refuse(ErrOutOfScope)
	}
	if gr.Tier == Critical {
		return []Record{rec}, nil
	}
	return nil, nil
}
