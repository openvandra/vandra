package plugin

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// RecordKind is what an audit record of a grant says happened.
type RecordKind string

const (
	RecordGranted RecordKind = "granted"
	// RecordProposed is a critical grant asked for, waiting for its
	// confirmation.
	RecordProposed RecordKind = "proposed"
	RecordRevoked  RecordKind = "revoked"
	// RecordUsed is one use of a permission audited at every use.
	RecordUsed    RecordKind = "used"
	RecordRefused RecordKind = "refused"
)

var auditKinds = map[RecordKind]apppb.AuditKind{
	RecordGranted:  apppb.AuditKind_AUDIT_KIND_PLUGIN_GRANTED,
	RecordProposed: apppb.AuditKind_AUDIT_KIND_PLUGIN_PROPOSED,
	RecordRevoked:  apppb.AuditKind_AUDIT_KIND_PLUGIN_REVOKED,
	RecordUsed:     apppb.AuditKind_AUDIT_KIND_PLUGIN_USED,
	RecordRefused:  apppb.AuditKind_AUDIT_KIND_PLUGIN_REFUSED,
}

// Record is what the kernel audits of a grant. The
// caller writes it to the audit log, in the transaction of what it
// records where it has one.
type Record struct {
	Kind       RecordKind
	Instance   string
	Generation Generation
	Permission string
	Tier       Tier
	Scope      Scope
	// By is who acted: a device's key in hex or "token:" and a token's id.
	By string
	// Expires is when the grant ends; zero if never or not known.
	Expires   time.Time
	Permanent bool
	MaxAge    time.Duration
	// Proposal is the critical proposal made, confirmed or refused.
	Proposal string
	// Reason is why a refusal was made.
	Reason string
}

// Event is r as the audit log keeps it. A record whose actor is neither
// a token nor a device key is refused, never written without its actor.
func (r Record) Event() (*apppb.AuditEvent, error) {
	p := &apppb.PluginGrantAudit{Instance: r.Instance, Permission: r.Permission, ScopeKind: r.Scope.Kind, ScopeId: r.Scope.ID,
		Permanent: r.Permanent, MaxAgeMs: r.MaxAge.Milliseconds(), Proposal: r.Proposal}
	e := &apppb.AuditEvent{Kind: auditKinds[r.Kind], Reason: r.Reason, Plugin: p}
	if token, ok := strings.CutPrefix(r.By, "token:"); ok {
		p.Token = token
	} else if key, err := hex.DecodeString(r.By); err == nil {
		e.By = key
	} else {
		return nil, fmt.Errorf("plugin: record actor %q is neither a token nor a device key", r.By)
	}
	if r.Generation != (Generation{}) {
		p.Generation = r.Generation[:]
	}
	if r.Tier != 0 {
		p.Tier = r.Tier.String()
	}
	if !r.Expires.IsZero() {
		p.ExpiresMs = r.Expires.UnixMilli()
	}
	return e, nil
}
