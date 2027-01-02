package app

import (
	"context"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

type tokenKey struct{}

// withToken is ctx carrying t, a token whose secret a caller proved: the
// one way a request becomes a token's. Only this Node's own HTTP API sets
// it, and the call another Node of the Network makes here for a token
// presented there (tokenForwarder); a connection's requests never carry
// it.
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

// viaToken is the token a call of peer came with, as the people reading
// a message it sends see it named; nil for any other caller.
func viaToken(ctx context.Context, peer keywire.Peer) *apppb.TokenSender {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil
	}
	return &apppb.TokenSender{Id: t.GetId(), Name: t.GetName()}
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
	errDeviceOnly = tokenRefusal("forbidden", "this is answered on a device of the Network")
	errNotHere    = tokenRefusal("invalid", "the session is not this Node's")
)

type tokenError struct{ code, msg string }

func (e *tokenError) Error() string { return e.code + ": " + e.msg }

func tokenRefusal(code, msg string) error { return &tokenError{code, msg} }

// scopedRequest is what authorizeTokenScope found of a token's request:
// the session of this Node it names, if it names one.
type scopedRequest struct {
	session string
	req     *dynamicpb.Message
}

// authorizeTokenScope checks, for token t, what a request of method m,
// made at this Node, says: the session it names must be one of this
// Node's, within t's scope. A session may be named by id or by its
// vandra: URI; it is answered named by id. The methods that name no
// session are scoped by what they answer, or by what they make
// (tokenScoped). It is the one place a token's call is scoped, wherever
// the token was presented: a call of another Node's session is made, and
// scoped, there (callMethodAsToken).
func (a *App) authorizeTokenScope(ctx context.Context, t *apppb.Token, m *api.Method, payload []byte) (scopedRequest, error) {
	req := dynamicpb.NewMessage(m.Input)
	if err := proto.Unmarshal(payload, req); err != nil {
		return scopedRequest{}, invalid("malformed payload")
	}
	out := scopedRequest{req: req}
	if err := tokenSets(m, req); err != nil {
		return out, err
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
		if !here {
			return out, errNotHere
		}
		named = p.Session.String()
		req.Set(m.Session, protoreflect.ValueOfString(named))
	}
	out.session = named
	if m.Name == "session.update" {
		parent := req.Get(m.Input.Fields().ByName("parent")).String()
		if err := a.authorizeParent(ctx, t.GetScope(), parent); err != nil {
			return out, err
		}
	}
	return out, a.sessionInScope(ctx, t.GetScope(), named)
}

// tokenSets refuses what a token may not set in req, a request of m.
func tokenSets(m *api.Method, req *dynamicpb.Message) error {
	// A file a message carries is one its sender uploaded, and a token
	// uploads none: the uploads there are devices' and guests'.
	if f := m.Input.Fields().ByName("attachments"); f != nil && req.Get(f).List().Len() > 0 {
		return tokenRefusal("invalid", "a token's message carries no files")
	}
	// What a token's schema leaves out is not a token's to set.
	fields := m.Input.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		if omit, _ := proto.GetExtension(f.Options(), apppb.E_TokenOmit).(bool); omit && req.Has(f) {
			return tokenRefusal("invalid", api.ArgName(f)+" is not a token's to set")
		}
	}
	return nil
}

func (a *App) authorizeParent(ctx context.Context, scope *apppb.TokenScope, parent string) error {
	if parent == "" {
		return nil
	}
	p, here, err := a.sessionOn(parent)
	if err != nil {
		return err
	}
	if !here {
		return tokenRefusal("unsupported", "a parent must be a session of this Node")
	}
	return a.sessionInScope(ctx, scope, p.Session.String())
}

// sessionInScope refuses session id of this Node unless scope reaches it;
// one the Node does not have is refused alike, telling nothing.
func (a *App) sessionInScope(ctx context.Context, scope *apppb.TokenScope, id string) error {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return nil
	case *apppb.TokenScope_Node:
		if k.Node.GetNode() == a.selfID() {
			return nil
		}
	case *apppb.TokenScope_Session:
		if validID(id) && k.Session == a.sessionURI(id) {
			return nil
		}
	case *apppb.TokenScope_Project:
		if s, ok := a.storedSession(ctx, id); ok && a.scopeReaches(scope, s) {
			return nil
		}
	}
	return errTokenScope
}

// scopeReaches says whether scope reaches s, one of this Node's sessions.
func (a *App) scopeReaches(scope *apppb.TokenScope, s *apppb.Session) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return true
	case *apppb.TokenScope_Node:
		return k.Node.GetNode() == a.selfID()
	case *apppb.TokenScope_Session:
		return k.Session == a.sessionURI(s.GetId())
	case *apppb.TokenScope_Project:
		return k.Project.GetNode() == a.selfID() && inProject(s, k.Project.GetDir())
	}
	return false
}

// scopeHere refuses a scope naming another Node than this one.
func (a *App) scopeHere(scope *apppb.TokenScope) error {
	if n, ok := a.scopeNode(scope); ok && !a.isSelf(n) {
		return errTokenScope
	}
	return nil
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
// is scoped below, by what it makes, or where it answers (session.list
// and prompt.list list only what the token's scope reaches); agent.list
// says only what any session of the Node may run with.
var tokenScoped = map[string]bool{
	"node.compactPolicy":     true,
	updateCheckQuery:         true,
	updateInstallQuery:       true,
	updateAllCommand:         true,
	"api.catalogue":          true,
	tokenSelfQuery:           true,
	nodeListQuery:            true,
	projectListQuery:         true,
	historyListQuery:         true,
	"project.add":            true,
	"project.remove":         true,
	"project.refreshHistory": true,
	"session.list":           true,
	"agent.list":             true,
	branchQuery:              true,
	worktreesQuery:           true,
	addWorktreeQuery:         true,
	agentOperationsQuery:     true,
	processListQuery:         true,
	limitsListQuery:          true,
	"request.list":           true,
	promptListQuery:          true,
	"session.search":         true,
	"session.create":         true,
	"request.answer":         true,
	pluginConfigure:          true,
	pluginOpQuery:            true,
	pluginListQuery:          true,
	pluginInfoQuery:          true,
	pluginStatsQuery:         true,
	pluginDisable:            true,
	pluginRevoke:             true,
	pluginRestart:            true,
	pluginRetry:              true,
}

// authorizeUnnamed scopes the request of a method in tokenScoped.
func (a *App) authorizeUnnamed(ctx context.Context, t *apppb.Token, m *api.Method, req *dynamicpb.Message) error {
	scope := t.GetScope()
	switch m.Name {
	case updateAllCommand:
		if scope.GetNetwork() == nil {
			return errTokenScope
		}
		return nil
	case updateCheckQuery, updateInstallQuery:
		if scope.GetNetwork() == nil && scope.GetNode() == nil {
			return errTokenScope
		}
		return a.scopeHere(scope)
	case limitsListQuery, agentListQuery, projectListQuery, historyListQuery:
		return a.scopeHere(scope)
	case "project.refreshHistory":
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		if _, ok := scope.GetKind().(*apppb.TokenScope_Session); ok {
			return errTokenScope
		}
		return a.scopeHere(scope)
	case "project.add", "project.remove":
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		if err := a.scopeHere(scope); err != nil {
			return err
		}
		path := req.Get(m.Input.Fields().ByName("path")).String()
		if !cleanAbs(path) {
			return invalid("path must be an absolute, clean path")
		}
		if a.wholeNode(scope) {
			return nil
		}
		if k, ok := scope.GetKind().(*apppb.TokenScope_Project); ok && k.Project.GetNode() == a.selfID() && within(realDir(k.Project.GetDir()), resolvedPath(path)) {
			return nil
		}
		return errTokenScope
	case branchQuery:
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		path := req.Get(m.Input.Fields().ByName("path")).String()
		return a.authorizeWorktreePath(ctx, scope, path, true)
	case worktreesQuery, addWorktreeQuery:
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		path := req.Get(m.Input.Fields().ByName("path")).String()
		return a.authorizeWorktreePath(ctx, scope, path, m.Name != addWorktreeQuery)
	case pluginListQuery, pluginInfoQuery, pluginConfigure:
		if req.Get(m.Input.Fields().ByName("scope")).String() == "session" {
			id := req.Get(m.Input.Fields().ByName("session_id")).String()
			if !validID(id) {
				return errTokenScope
			}
			return a.sessionInScope(ctx, scope, id)
		}
		if !a.wholeNode(scope) {
			return errTokenScope
		}
	case pluginOpQuery:
		// A narrow token can only look up its own local settings command.
		return a.scopeHere(scope)
	case pluginStatsQuery, pluginRestart, pluginRetry:
		// Plugins are the Network's, run on each Node: a token reaches
		// them from the whole Network, or on its own Node.
		if !a.wholeNode(scope) {
			return errTokenScope
		}
	case pluginDisable, pluginRevoke:
		if scope.GetNetwork() == nil {
			return errTokenScope
		}
	case "node.compactPolicy", agentOperationsQuery:
		if !a.wholeNode(scope) {
			return errTokenScope
		}
	case "session.create":
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		var c apppb.CreateSession
		if err := remarshal(req, &c); err != nil {
			return err
		}
		k := scope.GetKind()
		if _, ok := k.(*apppb.TokenScope_Session); ok {
			return errTokenScope
		}
		// A token of a Node or a project makes sessions only there.
		if err := a.scopeHere(scope); err != nil {
			return err
		}
		project, inProject := k.(*apppb.TokenScope_Project)
		if err := a.authorizeParent(ctx, scope, c.GetParent()); err != nil {
			return err
		}
		// A copy takes the directory of the session it copies, which
		// must be in scope; a past entry takes its agent and directory,
		// which must be in scope; any other session is made in the
		// directory cwd names.
		if c.GetCopy() != "" {
			return a.sessionInScope(ctx, scope, c.GetCopy())
		}
		if c.GetFrom() != "" {
			row, ok, err := a.srv.Get(ctx, history, c.GetFrom())
			if err != nil {
				return err
			}
			if !ok {
				if inProject {
					return errTokenScope
				}
				return tokenRefusal("not_found", "no past session "+c.GetFrom())
			}
			p := &apppb.PastSession{}
			if proto.Unmarshal(row.Data, p) != nil {
				return invalid("malformed past session")
			}
			if inProject {
				if !a.pastInProject(project.Project.GetDir(), p) {
					return errTokenScope
				}
				if p.GetSession() != "" {
					if bound, ok := a.storedSession(ctx, p.GetSession()); ok && !a.scopeReaches(scope, bound) {
						return errTokenScope
					}
				}
				if c.GetCwd() != "" && c.GetCwd() != p.GetCwd() {
					return invalid("agent and cwd must match the past session")
				}
			}
			return nil
		}
		if inProject && (c.GetCwd() == "" || !within(project.Project.GetDir(), realDir(c.GetCwd()))) {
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
		// Scope is checked before dispatch. Do not reveal whether the
		// request exists to a token below the method's level.
		if t.GetLevel() < m.TokenLevel {
			return errTokenLevel
		}
		row, ok, err := a.srv.Get(ctx, requests, r.GetRequestId())
		if err != nil {
			return err
		}
		// A request outside the token's scope is indistinguishable from
		// a missing one, even when only a device may answer it.
		q := &apppb.Request{}
		if !ok || proto.Unmarshal(row.Data, q) != nil || a.sessionInScope(ctx, scope, q.GetSessionId()) != nil {
			return tokenRefusal("not_found", "no pending request "+r.GetRequestId())
		}
		// The Node's own asks are the user's to answer, on a device: a
		// consent to act on another session, a session to start (on any
		// machine, in any directory), a secret. As for guests, a token
		// answers only what a session's agent asks for its own turn.
		if q.GetPermission().GetNode() || q.GetStart() != nil || q.GetSecret() != nil {
			return errDeviceOnly
		}
		return nil
	case "session.search":
		// It finds past sessions of any agent, not only this Node's: a
		// project's token finds its project's, a session's none.
		if err := a.scopeHere(scope); err != nil {
			return err
		}
		switch k := scope.GetKind().(type) {
		case *apppb.TokenScope_Session:
			return errTokenScope
		case *apppb.TokenScope_Project:
			req.Set(m.Input.Fields().ByName("project"), protoreflect.ValueOfString(k.Project.GetDir()))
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
