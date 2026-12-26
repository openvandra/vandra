package bridgewire

import (
	"encoding/json"
	"time"

	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// Error is a bridge's failure as api's own error would say it, for the
// agent to act on it as on its API's: to compact a conversation too long,
// to wait out a limit or an overload, to pick another model.
func Error(e *apppb.BridgeError, api *API) *neutral.Error {
	n := &neutral.Error{Kind: neutral.ErrServer, Message: e.GetMessage()}
	switch e.GetKind() {
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID:
		n.Kind = neutral.ErrInvalidRequest
		if e.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH {
			tooLong(n, e, api)
		}
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH:
		n.Kind = neutral.ErrAuthentication
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA:
		n.Kind = neutral.ErrRateLimit
		if api == responses.Responses {
			n.Origin = responses.Name
			n.Type = "usage_limit_reached"
			n.Code = "usage_limit_reached"
			b, _ := json.Marshal((e.GetResetMs() + 999) / 1000)
			if e.GetResetMs() > 0 {
				n.Extra.Set(responses.Name, "resets_at", b)
			}
		}
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY:
		n.Kind = neutral.ErrOverloaded
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED:
		n.Kind = neutral.ErrPermission
		if e.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED {
			n.Kind = neutral.ErrNotFound
			if api == responses.Responses {
				n.Origin, n.Type, n.Code, n.Status = responses.Name, "invalid_request_error", "model_not_found", 404
			}
		}
	}
	if e.GetResetMs() > 0 {
		n.RetryAfter = max(time.Second, time.Until(time.UnixMilli(e.GetResetMs())))
	}
	return n
}

// tooLong words a conversation too long as api does: Anthropic's 400
// "prompt is too long: N tokens > M maximum", on which Claude Code
// compacts; OpenAI's context_length_exceeded, on which Codex does.
func tooLong(n *neutral.Error, e *apppb.BridgeError, api *API) {
	n.Reason = neutral.ReasonContextLength
	n.Message = bridge.TooLongMessage(e.GetTokens(), e.GetWindow())
	switch api {
	case anthropic.Messages:
		n.Origin, n.Type, n.Status = anthropic.Name, "invalid_request_error", 400
	case responses.Responses:
		n.Origin, n.Type, n.Code, n.Param, n.Status = responses.Name, "invalid_request_error", "context_length_exceeded", "input", 400
		n.Message = "Your input exceeds the context window of this model. Please adjust your input and try again."
	}
}
