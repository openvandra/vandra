package bridgewire

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// Each failure reaches the agent as its own API would say it, read back
// as the agent's client reads it: a prompt too long as the 400 it
// compacts on, a limit as a 429 with when to retry, an overload as an
// overload, a model not offered as not found.
func TestFailuresAreToldAsTheAgentsAPIWould(t *testing.T) {
	reset := time.Now().Add(90 * time.Second).UnixMilli()
	for _, c := range []struct {
		api    *API
		err    *apppb.BridgeError
		status int
		check  func(*neutral.Error) bool
		after  bool
	}{
		{anthropic.Messages, bridge.TooLong(227000, 200000), 400, func(e *neutral.Error) bool {
			return e.Reason == neutral.ReasonContextLength && e.Type == "invalid_request_error" && e.Message == "prompt is too long: 227000 tokens > 200000 maximum"
		}, false},
		{responses.Responses, bridge.TooLong(227000, 200000), 400, func(e *neutral.Error) bool {
			return e.Code == "context_length_exceeded"
		}, false},
		{anthropic.Messages, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA, Message: "limit", ResetMs: reset}, 429, func(e *neutral.Error) bool {
			return e.Kind == neutral.ErrRateLimit
		}, true},
		{anthropic.Messages, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Message: "busy"}, 529, func(e *neutral.Error) bool {
			return e.Kind == neutral.ErrOverloaded
		}, false},
		{anthropic.Messages, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED, Message: "no"}, 404, func(e *neutral.Error) bool {
			return e.Kind == neutral.ErrNotFound
		}, false},
		{responses.Responses, &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED, Message: "no"}, 404, func(e *neutral.Error) bool {
			return e.Code == "model_not_found"
		}, false},
	} {
		rec := httptest.NewRecorder()
		w, err := NewWriter(c.api, rec, &neutral.Request{Model: "synthetic", Stream: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: c.err}}); err != nil {
			t.Fatal(err)
		}
		_, readErr := c.api.ReadResponse(rec.Result())
		got, ok := readErr.(*neutral.Error)
		if rec.Code != c.status || !ok || !c.check(got) || c.after != (rec.Header().Get("Retry-After") != "") {
			t.Errorf("%s %v: status %d, retry-after %q, read %+v; %s", c.api.Name(), c.err.GetKind(), rec.Code, rec.Header().Get("Retry-After"), got, rec.Body)
		}
	}
}
