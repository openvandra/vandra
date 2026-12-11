package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Bowl42/vandra/internal/app/internal/api"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/mcp"
)

// serveMCP answers one POST to /mcp for token t: one MCP message, its
// tools those of vandra mcp. Each request holds one of the token's call
// slots, as an API call does, until its answer is written; a tool call is
// made and recorded as the API's are.
func (a *App) serveMCP(w http.ResponseWriter, r *http.Request, t *apppb.Token) {
	ctx, end, ok := a.beginTokenCall(r.Context(), t)
	defer end()
	if !ok {
		apiError(ctx, w, http.StatusTooManyRequests, "busy", "the token has as many calls under way as it may")
		return
	}
	body, status, code, msg := readAPIBody(w, r)
	if status != 0 {
		apiError(ctx, w, status, code, msg)
		return
	}
	tools := &tokenTools{a: a, t: t, r: r}
	status, answer := mcp.HandleHTTP(ctx, tools, r.Header, body)
	if answer == nil {
		w.WriteHeader(status)
		return
	}
	outcome := writeAnswer(ctx, w, status, answer, cmp.Or(tools.outcome, "ok"))
	if tools.call != nil {
		tools.call.Outcome = outcome
		a.recordTokenCall(context.WithoutCancel(r.Context()), t, tools.call)
	}
}

// tokenTools are a token's methods as MCP tools, for one request.
type tokenTools struct {
	a *App
	t *apppb.Token
	r *http.Request
	// call is the record of the tool call the request made, if it made
	// one; outcome is its refusal's code, if it was refused.
	call    *apppb.TokenCall
	outcome string
}

func (b *tokenTools) Tools(context.Context) ([]mcp.Tool, error) {
	doc, err := api.OpenAPIFor(b.t.GetLevel())
	if err != nil {
		return nil, err
	}
	return mcp.ToolsFromOpenAPI(doc)
}

func (b *tokenTools) Call(ctx context.Context, tool mcp.Tool, args json.RawMessage) (json.RawMessage, error) {
	b.call = &apppb.TokenCall{Method: tool.Method, Address: b.r.RemoteAddr}
	m, ok := tokenMethod(tool.Method)
	if !ok {
		b.outcome = "not_found"
		return nil, errors.New("not_found: no such method for tokens")
	}
	out, err := b.a.callMethodAsToken(ctx, b.t, m, args, commandID(b.r, b.t), b.call)
	if err != nil {
		_, code, msg := apiFailure(err)
		b.outcome = code
		return nil, errors.New(code + ": " + truncate(msg, maxErrorMessage))
	}
	return out, nil
}

// mcpEndpoint is /mcp: POST alone, from no web page but the Node's own.
func (a *App) mcpEndpoint() http.HandlerFunc {
	serve := a.withToken(a.serveMCP)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			apiError(r.Context(), w, http.StatusMethodNotAllowed, "not_allowed", "MCP is served by POST")
			return
		}
		if !mcp.SameOrigin(r) {
			apiError(r.Context(), w, http.StatusForbidden, "forbidden", "not from a page of another origin")
			return
		}
		serve(w, r)
	}
}
