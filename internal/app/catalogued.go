package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
)

// catalogued registers handlers on a State under the catalogue's
// declarations: each name must be declared, as the kind it is served as,
// and is served to the peers the declaration names. Once all are
// registered, done says which declared ones have no handler.
type catalogued struct {
	channels map[string]state.ChannelHandler
	srv      *state.State
	served   map[string]bool
	errs     []error
	ordinary state.Admit
}

func newCatalogued(srv *state.State) *catalogued {
	return &catalogued{
		srv: srv, served: map[string]bool{},
		ordinary: queryAdmission(querySlots(), "too many concurrent queries"),
	}
}

// peers is the keywire access of callers: sessions call in process, not
// through keywire, and tokens and the Node's own machine through Local
// calls (methodPeers).
func peers(c api.Callers) state.Access {
	var a state.Access
	if c.Has(api.ByDevice) {
		a |= state.Members
	}
	if c.Has(api.ByNode) {
		a |= state.Nodes
	}
	if c.Has(api.ByGuest) {
		a |= state.Guests
	}
	return a
}

// methodPeers is peers for a method's callers: a query or command tokens
// or devices may call is open to the State's Local calls, which the HTTP
// API makes for a token and the control socket for the device of the
// Node's machine (CallAsDevice). Authorize still judges each by its peer.
func methodPeers(m *api.Method) state.Access {
	a := peers(m.Callers)
	if m.Kind != apppb.MethodKind_METHOD_KIND_CHANNEL && (m.Callers.Has(api.ByToken) || m.Callers.Has(api.ByDevice)) {
		a |= state.Local
	}
	return a
}

func (r *catalogued) method(name string, kinds ...apppb.MethodKind) (state.Access, bool) {
	m, ok := api.Node.Method(name)
	if !ok {
		r.errs = append(r.errs, fmt.Errorf("app: %s is served but not declared in api.proto", name))
		return 0, false
	}
	for _, k := range kinds {
		if m.Kind == k {
			if r.served[name] {
				r.errs = append(r.errs, fmt.Errorf("app: %s is served twice", name))
				return 0, false
			}
			r.served[name] = true
			return methodPeers(m), true
		}
	}
	r.errs = append(r.errs, fmt.Errorf("app: %s is declared a %s but served otherwise", name, m.Kind))
	return 0, false
}

func (r *catalogued) add(err error) {
	if err != nil {
		r.errs = append(r.errs, err)
	}
}

func (r *catalogued) HandleQuery(name string, src state.QuerySource, opts ...state.HandleOption) {
	if a, ok := r.method(name, apppb.MethodKind_METHOD_KIND_QUERY); ok {
		switch name {
		case followSessionQuery, tokenFollowQuery:
			opts = append(opts, state.WithAdmit(queryAdmission(followSlots(), "too many concurrent follows")), state.WithDeadline(QueryTimeout), state.WithMaxPayload(ordinaryQueryArgs))
		case consensusRecvQuery:
			opts = append(opts, state.WithAdmit(queryAdmission(consensusSlots, "too many consensus batches")), state.WithDeadline(deliverWait), state.WithMaxPayload(maxConsensusArgs))
		case archiveActQuery:
			// Past archiveLimit, so that what it could archive still is.
			opts = append(opts, state.WithAdmit(r.ordinary), state.WithDeadline(actTimeout), state.WithMaxPayload(ordinaryQueryArgs))
		default:
			opts = append(opts, state.WithAdmit(r.ordinary), state.WithDeadline(10*time.Second), state.WithMaxPayload(ordinaryQueryArgs))
		}
		r.add(r.srv.HandleQuery(name, src, a, opts...))
	}
}

func (r *catalogued) Handle(name string, h state.CommandHandler, opts ...state.HandleOption) {
	if a, ok := r.method(name, apppb.MethodKind_METHOD_KIND_COMMAND); ok {
		r.add(r.srv.Handle(name, h, a, opts...))
	}
}

func (r *catalogued) HandleUnlocked(name string, h state.UnlockedHandler, opts ...state.HandleOption) {
	if a, ok := r.method(name, apppb.MethodKind_METHOD_KIND_COMMAND); ok {
		r.add(r.srv.HandleUnlocked(name, h, a, opts...))
	}
}

func (r *catalogued) HandleChannel(name string, h state.ChannelHandler, opts ...state.HandleOption) {
	if a, ok := r.method(name, apppb.MethodKind_METHOD_KIND_CHANNEL); ok {
		if a&state.Members != 0 {
			if r.channels == nil {
				r.channels = make(map[string]state.ChannelHandler)
			}
			r.channels[name] = h
		}
		r.add(r.srv.HandleChannel(name, h, a, opts...))
	}
}

func (r *catalogued) surface(kind apppb.SurfaceKind, prefix string) (state.Access, bool) {
	s, ok := api.Node.Surface(kind, prefix)
	if !ok || s.Name != prefix || !s.Prefix {
		r.errs = append(r.errs, fmt.Errorf("app: %s %q is served but not declared in api.proto", kind, prefix))
		return 0, false
	}
	return peers(s.Callers), true
}

func (r *catalogued) HandleLogs(prefix string, src state.LogSource, opts ...state.HandleOption) {
	if a, ok := r.surface(apppb.SurfaceKind_SURFACE_KIND_LOG, prefix); ok {
		r.add(r.srv.HandleLogs(prefix, src, a, opts...))
	}
}

func (r *catalogued) HandleBlobs(prefix string, src state.BlobSource, opts ...state.HandleOption) {
	if a, ok := r.surface(apppb.SurfaceKind_SURFACE_KIND_BLOB, prefix); ok {
		r.add(r.srv.HandleBlobs(prefix, src, a, opts...))
	}
}

func (r *catalogued) HandleBlobWrites(prefix string, sink state.BlobSink) {
	if a, ok := r.surface(apppb.SurfaceKind_SURFACE_KIND_BLOB_WRITE, prefix); ok {
		r.add(r.srv.HandleBlobWrites(prefix, sink, a))
	}
}

// done fails for every declared method left without a handler, and for
// every registration that failed.
func (r *catalogued) done() error {
	for _, m := range api.Node.Methods() {
		if !r.served[m.Name] && peers(m.Callers) != 0 {
			r.errs = append(r.errs, fmt.Errorf("app: %s is declared in api.proto but not served", m.Name))
		}
	}
	return errors.Join(r.errs...)
}
