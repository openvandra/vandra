package exit

import (
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

// A borrower is told an engine's failure in its own words, bounded, unless
// the lender hides them; a prompt too long and a limit's reset reach it
// either way, and the lender's sign-in failing is never the borrower's.
func TestGuestEngineFailure(t *testing.T) {
	failure := func(f *apppb.BridgeError) *apppb.BridgeEvent {
		return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: f}}
	}
	long := strings.Repeat("é", 4000)
	for _, c := range []struct {
		hide bool
		in   *apppb.BridgeError
		want *apppb.BridgeError
	}{
		{false, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "weekly limit reached", ResetMs: 99},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "weekly limit reached", ResetMs: 99}},
		{true, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "weekly limit reached", ResetMs: 99},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "the plan lent through this Exit has reached its usage limit", ResetMs: 99}},
		{false, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH, Message: "signed out"},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "signed out"}},
		{false, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: long},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: long[:4096]}},
		{true, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH, Tokens: 9, Window: 8, Message: "too long"},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH, Tokens: 9, Window: 8, Message: "prompt is too long: 9 tokens > 8 maximum"}},
	} {
		got := guestEngineEvent(failure(c.in), c.hide).GetError()
		if got.String() != c.want.String() {
			t.Errorf("hide %v: %v, want %v", c.hide, got, c.want)
		}
	}
}
