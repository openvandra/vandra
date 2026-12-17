package plugin

// RecordKind is what an audit record of a grant or device says happened.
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
