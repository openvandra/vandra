package bridgewire

import (
	"encoding/json"
	"time"

	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func Error(e *apppb.BridgeError, api *API) *neutral.Error {
	n := &neutral.Error{Kind: neutral.ErrServer, Message: e.GetMessage()}
	switch e.GetKind() {
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID:
		n.Kind = neutral.ErrInvalidRequest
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
	}
	if e.GetResetMs() > 0 {
		n.RetryAfter = max(time.Second, time.Until(time.UnixMilli(e.GetResetMs())))
	}
	return n
}
