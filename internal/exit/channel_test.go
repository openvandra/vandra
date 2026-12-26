package exit

import (
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestGuestEngineFailure(t *testing.T) {
	failure := func(f *apppb.BridgeError) *apppb.BridgeEvent {
		return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: f}}
	}
	long := strings.Repeat("é", 4000)
	for _, c := range []struct {
		in   *apppb.BridgeError
		want *apppb.BridgeError
	}{
		{&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "weekly limit reached", ResetMs: 99},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "the plan lent through this Exit has reached its usage limit", ResetMs: 99}},
		{&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH, Message: "signed out"},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "the Exit engine could not answer this turn"}},
		{&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: long},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "the Exit engine could not answer this turn"}},
		{&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH, Tokens: 9, Window: 8, Message: "too long"},
			&apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH, Tokens: 9, Window: 8, Message: "prompt is too long: 9 tokens > 8 maximum"}},
	} {
		got := guestEngineEvent(failure(c.in), true).GetError()
		if got.String() != c.want.String() {
			t.Errorf("%v, want %v", got, c.want)
		}
	}
}
