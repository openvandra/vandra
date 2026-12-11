package app

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/api"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// beginTokenCall takes one of token t's call slots: the call's context
// ends with its time, its token's revocation (its cause errTokenRevoked)
// or parent's end. A call takes its slot before anything of it is done or
// recorded, so a token writes at most so many records at once; one past
// the bound is refused (ok false) unrecorded. end gives the slot back.
func (a *App) beginTokenCall(parent context.Context, t *apppb.Token) (ctx context.Context, end func(), ok bool) {
	revoked, revoke := context.WithCancelCause(parent)
	ctx, cancel := context.WithTimeout(revoked, apiCallLimit)
	done, ok := a.tokenCalls.begin(t.GetId(), false, func() { revoke(errTokenRevoked) })
	return ctx, func() {
		if ok {
			done()
		}
		cancel()
		revoke(nil)
	}, ok
}

// tokenMethod is the method named name, if tokens may call it.
func tokenMethod(name string) (*api.Method, bool) {
	m, ok := api.Node.Method(name)
	return m, ok && m.Callers.Has(api.ByToken)
}

// callMethodAsToken makes one call of m for token t, its request body as
// JSON, under command id id: decoded, authorized for the token's scope and
// level, made, and its answer encoded as JSON. call is noted with the
// session the call reached. An error is answered as apiFailure says.
func (a *App) callMethodAsToken(ctx context.Context, t *apppb.Token, m *api.Method, body []byte, id [16]byte, call *apppb.TokenCall) ([]byte, error) {
	req := dynamicpb.NewMessage(m.Input)
	if err := api.Decode(body, req); err != nil {
		return nil, tokenRefusal("invalid", "the request is not "+string(m.Input.FullName())+" as JSON: "+err.Error())
	}
	payload, err := deterministic.Marshal(req)
	if err != nil {
		return nil, tokenRefusal("invalid", "the request could not be encoded")
	}
	scoped, err := a.authorizeTokenScope(ctx, t, m, payload)
	call.Session = scoped.session
	if err != nil {
		return nil, err
	}
	if payload, err = deterministic.Marshal(scoped.req); err != nil {
		return nil, err
	}
	answer, err := a.callAsToken(ctx, t, m, scoped.node, id, payload)
	if err != nil {
		return nil, err
	}
	res := dynamicpb.NewMessage(m.Output)
	if err := proto.Unmarshal(answer, res); err != nil {
		return nil, tokenRefusal("internal", "the answer could not be read")
	}
	out, err := protojson.Marshal(res)
	if err != nil {
		return nil, tokenRefusal("internal", "the answer could not be encoded")
	}
	return out, nil
}
