package app

import (
	"context"
	"errors"
	"sync/atomic"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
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
// JSON, under command id id: decoded, made at the Node it is for (this
// one or another of the Network), authorized there for the token's scope
// and level, and its answer encoded as JSON. call is noted with the
// session the call named and the Node it was made at. An error is
// answered as apiFailure says.
func (a *App) callMethodAsToken(ctx context.Context, t *apppb.Token, m *api.Method, body []byte, id [16]byte, call *apppb.TokenCall) ([]byte, error) {
	req := dynamicpb.NewMessage(m.Input)
	if err := api.Decode(body, req); err != nil {
		return nil, tokenRefusal("invalid", "the request is not "+string(m.Input.FullName())+" as JSON: "+err.Error())
	}
	if err := tokenSets(m, req); err != nil {
		return nil, err
	}
	switch m.Name {
	case updateCheckQuery, updateInstallQuery, updateAllCommand:
		if t.GetLevel() < m.TokenLevel {
			return nil, errTokenLevel
		}
		operation := req.Get(m.Input.Fields().ByName("operation_id")).String()
		if !validUpdateID(operation) {
			return nil, invalid("operationId must be 1 to 128 printable bytes")
		}
		id = updateCommandID(t.GetId(), m.Name, operation)
	}
	if m.Name == requestListQuery {
		read := &atomic.Bool{}
		ctx = context.WithValue(ctx, requestInputReadKey{}, read)
		defer func() { call.RequestInput = read.Load() }()
	}
	var answer []byte
	if shouldFanOut(m, req) {
		var err error
		if answer, err = a.fanOutTokenQuery(ctx, t, m, req); err != nil {
			return nil, err
		}
	} else {
		node, err := a.tokenCallNode(t, m, req, call)
		if err != nil {
			return nil, err
		}
		payload, err := deterministic.Marshal(req)
		if err != nil {
			return nil, tokenRefusal("invalid", "the request could not be encoded")
		}
		if !a.isSelf(node) {
			call.Node = uri.ID(node).String()
		}
		field := m.Input.Fields().ByName("claude_auto_memory")
		if answer, err = a.tokenCallAt(ctx, node, t, m, id, payload, field != nil && req.Has(field)); err != nil {
			return nil, err
		}
	}
	if m.Name == "session.archive" {
		return archiveAnswer(answer)
	}
	res := dynamicpb.NewMessage(m.Output)
	if err := proto.Unmarshal(answer, res); err != nil {
		return nil, tokenRefusal("internal", "the answer could not be read")
	}
	// Preserve empty windows and isExit=false for quota monitors.
	out, err := (protojson.MarshalOptions{EmitDefaultValues: m.Name == limitsListQuery}).Marshal(res)
	if err != nil {
		return nil, tokenRefusal("internal", "the answer could not be encoded")
	}
	return out, nil
}

func shouldFanOut(m *api.Method, req *dynamicpb.Message) bool {
	if !fanned[m.Name] {
		return false
	}
	if m.Name == projectListQuery || m.Name == historyListQuery {
		if f := m.Input.Fields().ByName("node"); f != nil && req.Get(f).String() != "" {
			return false
		}
	}
	return true
}

// tokenCallNode is the Node a token's request of m is for: the Node of the
// session it names, by URI; a session named by id is of the Node the
// token's scope names, else this one's. A method naming no session is
// made at the Node its node field names, which it leaves empty, else at
// the scope's Node, else here.
func (a *App) tokenCallNode(t *apppb.Token, m *api.Method, req *dynamicpb.Message, call *apppb.TokenCall) (keywire.NodeID, error) {
	if m.Session != nil {
		named := req.Get(m.Session).String()
		call.Session = named
		if p, err := uri.Parse(named); err == nil && p.Kind == uri.KindSession {
			if _, err := a.parseIn(named, uri.KindSession); err != nil {
				return keywire.NodeID{}, invalid("not a session's URI")
			}
			return keywire.NodeID(p.Node), nil
		}
		return a.tokenNode(t.GetScope(), "")
	}
	f := m.Input.Fields().ByName("node")
	if f == nil {
		_, self := a.self()
		return self, nil
	}
	named := req.Get(f).String()
	if m.Name == pluginOpQuery && named != "" {
		node, err := a.tokenNode(t.GetScope(), named)
		if err != nil {
			return node, err
		}
		req.Set(f, protoreflect.ValueOfString(uri.ID(node).String()))
		return node, nil
	}
	req.Clear(f)
	return a.tokenNode(t.GetScope(), named)
}

// tokenCallAt makes a token's call at node: here, or there for this Node.
func (a *App) tokenCallAt(ctx context.Context, node keywire.NodeID, t *apppb.Token, m *api.Method, id [16]byte, payload []byte, memory bool) ([]byte, error) {
	if a.isSelf(node) {
		if m.Name == requestListQuery {
			ctx = context.WithValue(ctx, localRequestListKey{}, true)
		}
		return a.makeTokenCall(ctx, t, m, id, payload)
	}
	if a.Nodes == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node reaches no other"}
	}
	args, err := proto.Marshal(&apppb.ForwardTokenCall{Token: t.GetId(), Method: m.Name, Payload: payload, CommandId: id[:]})
	if err != nil {
		return nil, err
	}
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "the Node " + a.nodeLabel(node) + " cannot be reached"}
	}
	if memory {
		if t.GetLevel() < m.TokenLevel {
			return nil, errTokenLevel
		}
		if err := requireClaudeMemory(ctx, cl); err != nil {
			return nil, err
		}
	}
	var b []byte
	route := tokenRoute(m)
	if route == tokenArchiveCommand {
		if err := requireArchiveCascade(ctx, cl); err != nil {
			return nil, err
		}
	}
	switch route {
	case tokenForwardCommand, tokenArchiveCommand:
		b, err = cl.CommandResult(ctx, id, route, args)
	case tokenFollowQuery:
		b, err = remoteFollow(ctx, cl, tokenFollowQuery, args)
	default:
		b, err = cl.Query(ctx, tokenForwardQuery, args)
	}
	var f *state.Failure
	var rej *state.Rejection
	if route == tokenArchiveCommand && errors.As(err, &rej) && rej.Code == "unknown_command" {
		return nil, archiveUpgrade()
	}
	if err != nil && !errors.As(err, &f) && !errors.As(err, &rej) && ctx.Err() == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "the Node " + a.nodeLabel(node) + " cannot be reached"}
	}
	if err != nil {
		return nil, err
	}
	var out apppb.ForwardedAnswer
	if err := proto.Unmarshal(b, &out); err != nil {
		return nil, tokenRefusal("internal", "the answer could not be read")
	}
	return out.GetAnswer(), nil
}

// nodeLabel is node's name, else its id.
func (a *App) nodeLabel(node keywire.NodeID) string {
	if n := a.nodeName(node); n != "" {
		return n
	}
	return uri.ID(node).String()
}

// makeTokenCall makes a token's call here: scoped (authorizeTokenScope),
// then made as the token, which checks its level.
func (a *App) makeTokenCall(ctx context.Context, t *apppb.Token, m *api.Method, id [16]byte, payload []byte) ([]byte, error) {
	scoped, err := a.authorizeTokenScope(ctx, t, m, payload)
	if err != nil {
		return nil, err
	}
	if payload, err = deterministic.Marshal(scoped.req); err != nil {
		return nil, err
	}
	return a.callAsToken(ctx, t, m, id, payload)
}

const (
	tokenForwardQuery   = "token.query"
	tokenFollowQuery    = "token.follow"
	tokenForwardCommand = "token.call"
	tokenArchiveCommand = "token.archive"
)

func tokenRoute(m *api.Method) string {
	if m.Name == "session.archive" {
		return tokenArchiveCommand
	}
	if m.Name == followSessionQuery {
		return tokenFollowQuery
	}
	if m.Kind == apppb.MethodKind_METHOD_KIND_COMMAND {
		return tokenForwardCommand
	}
	return tokenForwardQuery
}

// tokenForwarder makes here a call a token made at another Node of the
// Network, which proved its secret: for the token as this Node holds it,
// so one revoked or expired here is refused, and within its call slots
// here, so its revocation ends it.
type tokenForwarder struct {
	a     *App
	route string
}

func (q tokenForwarder) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	a := q.a
	var f apppb.ForwardTokenCall
	if proto.Unmarshal(args, &f) != nil || len(f.GetCommandId()) != 16 {
		return nil, invalid("malformed call")
	}
	t, live := a.keptToken(ctx, f.GetToken())
	if !live {
		return nil, asRejection(errTokenEnded)
	}
	m, ok := tokenMethod(f.GetMethod())
	if !ok {
		return nil, invalid("no such method for tokens")
	}
	route := tokenRoute(m)
	if q.route != route {
		if route == tokenArchiveCommand {
			return nil, archiveUpgrade()
		}
		if route == tokenFollowQuery {
			return nil, followUpgrade()
		}
		return nil, invalid("wrong route for this token method")
	}
	ctx, end, ok := a.beginTokenCall(ctx, t)
	defer end()
	if !ok {
		return nil, &state.Rejection{Code: "busy", Message: "the token has as many calls under way as it may"}
	}
	answer, err := a.makeTokenCall(ctx, t, m, [16]byte(f.GetCommandId()), f.GetPayload())
	// Keep temporary update failures out of the forwarding ledger too.
	if (m.Name == updateCheckQuery || m.Name == updateInstallQuery) && transientUpdateFailure(err) {
		return nil, err
	}
	if err != nil {
		return nil, asRejection(err)
	}
	return proto.Marshal(&apppb.ForwardedAnswer{Answer: answer})
}

// asRejection is err as the asking Node is told it: a token's refusal, or
// the call's failure here, keeps its code.
func asRejection(err error) error {
	var te *tokenError
	var f *state.Failure
	switch {
	case errors.As(err, &te):
		return &state.Rejection{Code: te.code, Message: te.msg}
	case errors.As(err, &f):
		return &state.Rejection{Code: f.Code, Message: f.Message}
	}
	return err
}
