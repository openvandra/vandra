package router

import (
	"context"
	"encoding/json"
	"errors"
)

// Router chooses an upstream for a bridged turn. Decide always answers a
// valid decision, the pick itself when it falls back, and then says why.
type Router interface {
	Info() RouterInfo
	Decide(ctx context.Context, request RouteRequest) (RouteDecision, error)
	Close()
}

var (
	_ Router = (*Plugin)(nil)
	_ Router = (*Inproc)(nil)
)

// Why a router fell back to the pick.
var (
	ErrBusy     = errors.New("router: busy with another turn")
	ErrClosed   = errors.New("router: closed")
	ErrBackoff  = errors.New("router: failed recently; waiting before starting it again")
	ErrStart    = errors.New("router: did not start")
	ErrChanged  = errors.New("router: restarted with another identity")
	ErrRequest  = errors.New("router: invalid request")
	ErrDecision = errors.New("router: invalid decision")
)

// Inproc is a router the Node runs as a function, as the shipped ones.
type Inproc struct {
	info  RouterInfo
	route func(RouteRequest) RouteDecision
}

// Bind resolves only strategies compiled into the Node.
func Bind(id, name string, raw json.RawMessage) (*Inproc, error) {
	var declaration map[string]string
	if json.Unmarshal(raw, &declaration) != nil || len(declaration) != 1 || declaration["strategy"] != "last-reachable" {
		return nil, errors.New("router: unsupported strategy declaration")
	}
	return &Inproc{info: RouterInfo{ID: id, Name: name}, route: Sticky}, nil
}

func (r *Inproc) Info() RouterInfo {
	return RouterInfo{ID: r.info.ID, Name: r.info.Name, Capabilities: append([]string(nil), r.info.Capabilities...)}
}

func (r *Inproc) Decide(ctx context.Context, request RouteRequest) (RouteDecision, error) {
	fallback := RouteDecision{Candidate: request.Pick}
	if err := ctx.Err(); err != nil {
		return fallback, err
	}
	if ValidateRequest(request) != nil {
		return fallback, ErrRequest
	}
	d := r.route(request)
	if ValidateDecision(request, d) != nil {
		return fallback, ErrDecision
	}
	return d, nil
}

func (r *Inproc) Close() {}
