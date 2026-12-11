package app

import (
	"context"
	"slices"
	"strings"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/api"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

type tokenKey struct{}

// withToken is ctx carrying t, a token whose secret a caller proved: the
// one way a request becomes a token's. Only this Node's own HTTP API sets
// it; a connection's requests never carry it.
func withToken(ctx context.Context, t *apppb.Token) context.Context {
	return context.WithValue(ctx, tokenKey{}, t)
}

// tokenFrom is the token ctx carries for peer, if peer is the one its
// calls go as.
func tokenFrom(ctx context.Context, peer keywire.Peer) (*apppb.Token, bool) {
	t, ok := ctx.Value(tokenKey{}).(*apppb.Token)
	if !ok || peer.Role != 0 || peer.Key != tokenPeerKey(t.GetId()) {
		return nil, false
	}
	return t, true
}

// authorizeTokenLevel refuses a token below m's token level, or one
// revoked or expired since its call began.
func (a *App) authorizeTokenLevel(ctx context.Context, t *apppb.Token, m *api.Method) error {
	if _, live := a.keptToken(ctx, t.GetId()); !live {
		return errTokenEnded
	}
	if t.GetLevel() < m.TokenLevel {
		return errTokenLevel
	}
	return nil
}

var (
	errTokenEnded = tokenRefusal("unauthenticated", "the token was revoked or has expired")
	errTokenLevel = tokenRefusal("forbidden", "the token's level does not reach this method")
	errTokenScope = tokenRefusal("forbidden", "the token's scope does not reach this session")
	errNotLocal   = tokenRefusal("not_local", "a token changes only this Node's sessions")
	errDeviceOnly = tokenRefusal("forbidden", "this is answered on a device of the Network")
)

type tokenError struct{ code, msg string }

func (e *tokenError) Error() string { return e.code + ": " + e.msg }

func tokenRefusal(code, msg string) error { return &tokenError{code, msg} }

// scopedRequest is what authorizeTokenScope found of a token's request:
// the session it names, here or on another Node, if it names one.
type scopedRequest struct {
	session string
	// node is the Node that holds the session, zero for this one.
	node keywire.NodeID
	req  *dynamicpb.Message
}

// authorizeTokenScope checks, for token t, what a request of method m
// says: the session it names must be within t's scope, and on this Node
// unless m only reads and t's scope is the Network. A session may be
// named by id or by its vandra: URI; a request naming one of this Node's
// by URI is answered with it named by id. The methods that name no session
// are scoped by what they answer, or by what they make (tokenScoped).
func (a *App) authorizeTokenScope(ctx context.Context, t *apppb.Token, m *api.Method, payload []byte) (scopedRequest, error) {
	req := dynamicpb.NewMessage(m.Input)
	if err := proto.Unmarshal(payload, req); err != nil {
		return scopedRequest{}, invalid("malformed payload")
	}
	out := scopedRequest{req: req}
	// A file a message carries is one its sender uploaded, and a token
	// uploads none: the uploads there are devices' and guests'.
	if f := m.Input.Fields().ByName("attachments"); f != nil && req.Get(f).List().Len() > 0 {
		return out, tokenRefusal("invalid", "a token's message carries no files")
	}
	if m.Session == nil {
		if !tokenScoped[m.Name] {
			return out, errTokenScope
		}
		return out, a.authorizeUnnamed(ctx, t, m, req)
	}
	named := req.Get(m.Session).String()
	if named == "" {
		return out, invalid("a session is required")
	}
	if strings.HasPrefix(named, "vandra:") {
		p, here, err := a.sessionOn(named)
		if err != nil {
			return out, invalid("not a session's URI")
		}
		named = p.Session.String()
		if !here {
			out.node = keywire.NodeID(p.Node)
		}
		req.Set(m.Session, protoreflect.ValueOfString(named))
	}
	out.session = named
	if out.node != (keywire.NodeID{}) {
		readsOnly := m.TokenLevel == apppb.TokenLevel_TOKEN_LEVEL_READ && m.Callers.Has(api.ByNode)
		if !readsOnly {
			return out, errNotLocal
		}
		if t.GetScope().GetNetwork() == nil {
			return out, errTokenScope
		}
		return out, nil
	}
	return out, a.sessionInScope(ctx, t.GetScope(), named)
}

// sessionInScope refuses session id of this Node unless scope reaches it;
// one the Node does not have is refused alike, telling nothing.
func (a *App) sessionInScope(ctx context.Context, scope *apppb.TokenScope, id string) error {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return nil
	case *apppb.TokenScope_Session:
		if k.Session == id {
			return nil
		}
	case *apppb.TokenScope_Project:
		if s, ok := a.storedSession(ctx, id); ok && inProject(s, k.Project) {
			return nil
		}
	}
	return errTokenScope
}

// scopeReaches says whether scope reaches s, one of this Node's sessions.
func scopeReaches(scope *apppb.TokenScope, s *apppb.Session) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return true
	case *apppb.TokenScope_Session:
		return s.GetId() == k.Session
	case *apppb.TokenScope_Project:
		return inProject(s, k.Project)
	}
	return false
}

func (a *App) storedSession(ctx context.Context, id string) (*apppb.Session, bool) {
	row, ok, err := a.srv.Get(ctx, sessions, id)
	if err != nil || !ok {
		return nil, false
	}
	s := &apppb.Session{}
	return s, proto.Unmarshal(row.Data, s) == nil
}

// inProject says whether session s is of the project in directory dir:
// its directory or its checkout is dir or under it.
func inProject(s *apppb.Session, dir string) bool {
	if s.GetScratch() {
		return false
	}
	return within(dir, s.GetCwd()) || s.GetCheckout() != "" && within(dir, s.GetCheckout())
}

// tokenScoped are the methods open to tokens that name no session: each
// is scoped below, by what it makes or by filtering what it answers
// (scopeAnswer).
var tokenScoped = map[string]bool{
	"api.catalogue":  true,
	"session.list":   true,
	"session.search": true,
	"session.create": true,
	"request.answer": true,
}

// authorizeUnnamed scopes the request of a method in tokenScoped.
func (a *App) authorizeUnnamed(ctx context.Context, t *apppb.Token, m *api.Method, req *dynamicpb.Message) error {
	scope := t.GetScope()
	switch m.Name {
	case "session.create":
		var c apppb.CreateSession
		if err := remarshal(req, &c); err != nil {
			return err
		}
		k := scope.GetKind()
		if _, ok := k.(*apppb.TokenScope_Session); ok {
			return errTokenScope
		}
		project, inProject := k.(*apppb.TokenScope_Project)
		// A session made with a parent is recorded as that session's,
		// which a project's token does not name.
		if inProject && c.GetParent() != "" {
			return errTokenScope
		}
		// A copy takes the directory of the session it copies, which
		// must be in scope; any other session is made in the directory
		// cwd names, as a past one it continues must match.
		if c.GetCopy() != "" {
			return a.sessionInScope(ctx, scope, c.GetCopy())
		}
		if inProject && (c.GetCwd() == "" || !within(project.Project, realDir(c.GetCwd()))) {
			return errTokenScope
		}
		return nil
	case "request.answer":
		var r apppb.AnswerRequest
		if err := remarshal(req, &r); err != nil {
			return err
		}
		if r.GetRequestId() == "" {
			return invalid("a request is required")
		}
		// remember changes how the Node starts sessions from now on, a
		// setting only a device changes; a start choice says where and
		// how a session starts. Neither is a token's to give.
		if r.GetRemember() || r.GetStart() != nil {
			return errDeviceOnly
		}
		row, ok, err := a.srv.Get(ctx, requests, r.GetRequestId())
		if err != nil {
			return err
		}
		q := &apppb.Request{}
		if !ok || proto.Unmarshal(row.Data, q) != nil {
			// Reviews of guests' messages are a device's to answer.
			return errTokenScope
		}
		// The Node's own asks are the user's to answer, on a device: a
		// consent to act on another session, a session to start (on any
		// machine, in any directory), a secret. As for guests, a token
		// answers only what a session's agent asks for its own turn.
		if q.GetPermission().GetNode() || q.GetStart() != nil || q.GetSecret() != nil {
			return errDeviceOnly
		}
		return a.sessionInScope(ctx, scope, q.GetSessionId())
	case "session.search":
		// It finds past sessions of any agent, not only this Node's: a
		// project's token finds its project's, a session's none.
		switch k := scope.GetKind().(type) {
		case *apppb.TokenScope_Session:
			return errTokenScope
		case *apppb.TokenScope_Project:
			req.Set(m.Input.Fields().ByName("project"), protoreflect.ValueOfString(k.Project))
		}
	case "session.list":
		var l apppb.ListSessions
		if err := remarshal(req, &l); err != nil {
			return err
		}
		if l.GetScope() != "" || l.GetQuery() != "" {
			return invalid("scope and query are for sessions' agents")
		}
	}
	return nil
}

// scopeAnswer keeps, of what session.list answers token t, the sessions
// t's scope reaches; others answer as they are scoped already.
func (a *App) scopeAnswer(ctx context.Context, t *apppb.Token, m *api.Method, answer []byte) ([]byte, error) {
	if m.Name != "session.list" {
		return answer, nil
	}
	var l apppb.ListedSessions
	if err := proto.Unmarshal(answer, &l); err != nil {
		return nil, err
	}
	l.Sessions = slices.DeleteFunc(l.Sessions, func(s *apppb.ListedSession) bool {
		return a.sessionInScope(ctx, t.GetScope(), s.GetId()) != nil
	})
	return proto.Marshal(&l)
}

func remarshal(from *dynamicpb.Message, to proto.Message) error {
	b, err := proto.Marshal(from)
	if err == nil {
		err = proto.Unmarshal(b, to)
	}
	if err != nil {
		return invalid("malformed payload")
	}
	return nil
}
