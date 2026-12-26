package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
	"github.com/openvandra/vandra/internal/apppb"
)

// answerFunc answers a turn, sending its events until one ends it.
type answerFunc func(ctx context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error

// front serves one endpoint of an API agents call.
type front interface {
	serve(w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc)
}

type frontFunc func(w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc)

func (f frontFunc) serve(w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc) {
	f(w, r, body, answer)
}

// frontFor is the front serving endpoint, the path after a bridge's, as r
// asks it: Anthropic's and OpenAI's clients both list models at /v1/models.
func frontFor(endpoint string, r *http.Request) (front, bool) {
	anthropicClient := r.Header.Get("anthropic-version") != ""
	switch {
	case endpoint == "/v1/messages" && r.Method == http.MethodPost:
		return frontFunc(anthropicMessages), true
	case endpoint == "/v1/messages/count_tokens" && r.Method == http.MethodPost:
		return frontFunc(anthropicCount), true
	case endpoint == "/v1/models" && r.Method == http.MethodGet && anthropicClient:
		return frontFunc(func(w http.ResponseWriter, _ *http.Request, _ []byte, _ answerFunc) {
			writeFrontJSON(w, `{"data":[],"has_more":false,"first_id":null,"last_id":null}`)
		}), true
	case endpoint == "/v1/responses" && r.Method == http.MethodPost:
		return frontFunc(openaiResponses), true
	case endpoint == "/v1/models" && r.Method == http.MethodGet:
		// Codex keeps its own catalog when a provider lists none.
		return frontFunc(func(w http.ResponseWriter, _ *http.Request, _ []byte, _ answerFunc) {
			writeFrontJSON(w, `{"models":[]}`)
		}), true
	}
	return nil, false
}

func anthropicMessages(w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc) {
	serveModelwire(anthropic.Messages, w, r, body, answer)
}
func openaiResponses(w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc) {
	serveModelwire(responses.Responses, w, r, body, answer)
}
func writeFrontJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}
func frontError(api *bridgewire.API, w http.ResponseWriter, err error) {
	status, body := api.EncodeError(w.Header(), dialect.ErrorOf(err))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
func serveModelwire(api *bridgewire.API, w http.ResponseWriter, r *http.Request, body []byte, answer answerFunc) {
	limit := int64(64 << 20)
	if api == anthropic.Messages {
		limit = 32 << 20
	}
	in, err := api.Inbound(r, dialect.WithBody(body), dialect.WithMaxBody(limit))
	if err != nil {
		frontError(api, w, err)
		return
	}
	req, err := in.Decode()
	if err != nil {
		frontError(api, w, &neutral.Error{Kind: neutral.ErrInvalidRequest, Message: err.Error()})
		return
	}
	flat, err := bridgewire.Flatten(req)
	if err != nil {
		frontError(api, w, &neutral.Error{Kind: neutral.ErrInvalidRequest, Message: err.Error()})
		return
	}
	turn, err := bridgewire.Turn(flat, api.Name())
	if err != nil {
		frontError(api, w, &neutral.Error{Kind: neutral.ErrInvalidRequest, Message: err.Error()})
		return
	}
	if api == anthropic.Messages {
		turn.Model = bridgewire.MessagesModel(turn.Model, in.Betas())
		bridgewire.Deferred(body, turn)
	}
	for _, s := range in.SessionCandidates() {
		if len(s.ID) <= 256 {
			turn.Conversation = s.ID
			break
		}
	}
	out, err := bridgewire.NewWriter(api, w, req)
	if err != nil {
		frontError(api, w, err)
		return
	}
	err = answer(r.Context(), turn, out.Send)
	if !out.Done() {
		msg := "the answer ended without a stop"
		if err != nil {
			msg = err.Error()
		}
		_ = out.Send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, msg))
	}
}
func anthropicCount(w http.ResponseWriter, _ *http.Request, body []byte, _ answerFunc) {
	if len(body) > 32<<20 {
		frontError(anthropic.Messages, w, &neutral.Error{Kind: neutral.ErrTooLarge, Message: "request body exceeds limit"})
		return
	}
	var req struct{ System, Messages, Tools json.RawMessage }
	if err := json.Unmarshal(body, &req); err != nil {
		frontError(anthropic.Messages, w, &neutral.Error{Kind: neutral.ErrInvalidRequest, Message: err.Error()})
		return
	}
	writeFrontJSON(w, fmt.Sprintf(`{"input_tokens":%d}`, max(1, (len(req.System)+len(req.Messages)+len(req.Tools))/4)))
}
