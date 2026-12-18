package plugin

import "github.com/Bowl42/vandra/internal/apppb"

// RecordKind is what an audit record of a grant says happened.
type RecordKind string

const (
	RecordGranted RecordKind = "granted"
	// RecordProposed is a critical grant asked for, waiting for its
	// confirmation.
	RecordProposed RecordKind = "proposed"
	RecordRevoked  RecordKind = "revoked"
	// RecordUsed is one use of a critical grant.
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
	// By is who acted: a device's key or a token's id.
	By string
	// Reason is why a refusal was made, or what a proposal is.
	Reason string
}

// Event is r as the audit log keeps it.
func (r Record) Event() *apppb.AuditEvent {
	e := &apppb.AuditEvent{Kind: auditKinds[r.Kind], Reason: r.Reason, Plugin: &apppb.PluginGrantAudit{
		Instance: r.Instance, Permission: r.Permission, ScopeKind: r.Scope.Kind, ScopeId: r.Scope.ID, By: r.By,
	}}
	if r.Generation != (Generation{}) {
		e.Plugin.Generation = r.Generation[:]
	}
	if r.Tier != 0 {
		e.Plugin.Tier = r.Tier.String()
	}
	return e
}
