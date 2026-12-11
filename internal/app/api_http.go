package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/api"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The HTTP API's bounds.
const (
	maxAPIBody   = 1 << 20
	apiReadBody  = 30 * time.Second
	apiCallLimit = 90 * time.Second
)

// APIHandler serves the Node's HTTP API under /api/ to callers outside
// the Network, each with a personal access token:
//
//	POST /api/<method>      the method's request as JSON, its response as JSON
//	GET  /api/events        the events feed, as JSON or text/event-stream
//	GET  /api/openapi.json  the API as far as the caller's token reaches
//	POST /mcp               the token's methods as MCP tools, over
//	                        Streamable HTTP
//
// It answers only over TLS or from this machine, so a bearer token never
// crosses a network in the clear; unless the owner lets it answer plain
// HTTP from the local network too (privateTransport). It sends no CORS headers, so no web
// page of another origin reads its answers.
func (a *App) APIHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/openapi.json", a.withToken(a.serveOpenAPI))
	mux.HandleFunc("GET /api/events", a.withToken(a.serveEvents))
	mux.HandleFunc("POST /api/{method}", a.withToken(a.serveCall))
	mux.HandleFunc("/mcp", a.mcpEndpoint())
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		apiError(r.Context(), w, http.StatusNotFound, "not_found", "no such route")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !a.privateTransport(r) {
			apiError(r.Context(), w, http.StatusForbidden, "insecure", "the API answers over HTTPS, or from this machine")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// privateTransport says whether r came over TLS, or over loopback from
// this machine; or, if the owner allowed it (LAN.LANAPI), over plain HTTP
// from a private or link-local address. It goes by the connection's own
// peer, never by a header a proxy or the caller wrote.
func (a *App) privateTransport(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	ip, ok := remoteIP(r)
	if !ok {
		return false
	}
	return ip.IsLoopback() || (localAddress(ip) && a.LAN != nil && a.LAN.LANAPI())
}

// localAddress says whether ip is of a local network: 10/8, 172.16/12,
// 192.168/16, 169.254/16, fc00::/7 or fe80::/10.
func localAddress(ip netip.Addr) bool { return ip.IsPrivate() || ip.IsLinkLocalUnicast() }

func remoteIP(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	return ip.Unmap(), err == nil
}

type tokenHandler func(w http.ResponseWriter, r *http.Request, t *apppb.Token)

// withToken runs h for the token r presents, once it is proved. An
// address that presented too many bad ones is told to wait, but a valid
// token it presents still goes: another's guesses from the same address
// (behind one NAT, or a process of this machine) do not lock it out, and
// a token's 256 random bits leave guessing nothing to gain.
func (a *App) withToken(h tokenHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, _ := remoteIP(r)
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		t, live := a.liveToken(r.Context(), strings.TrimSpace(bearer))
		if !ok || !live {
			if !a.badTokens.allowed(ip, time.Now()) {
				w.Header().Set("Retry-After", "60")
				apiError(r.Context(), w, http.StatusTooManyRequests, "busy", "too many bad tokens from this address; try again later")
				return
			}
			a.badTokens.failed(ip, time.Now())
			w.Header().Set("WWW-Authenticate", `Bearer realm="vandra"`)
			apiError(r.Context(), w, http.StatusUnauthorized, "unauthenticated", "a valid token is required")
			return
		}
		h(w, r, t)
	}
}

// serveCall makes a call of a method for token t.
func (a *App) serveCall(w http.ResponseWriter, r *http.Request, t *apppb.Token) {
	ctx, end, ok := a.beginTokenCall(r.Context(), t)
	defer end()
	if !ok {
		apiError(ctx, w, http.StatusTooManyRequests, "busy", "the token has as many calls under way as it may")
		return
	}
	name := r.PathValue("method")
	call := &apppb.TokenCall{Method: name, Address: r.RemoteAddr}
	defer func() { a.recordTokenCall(context.WithoutCancel(r.Context()), t, call) }()
	fail := func(status int, code, msg string) {
		call.Outcome = apiError(ctx, w, status, code, msg)
	}
	m, ok := tokenMethod(name)
	if !ok {
		fail(http.StatusNotFound, "not_found", "no such method for tokens")
		return
	}
	body, release, status, code, msg := a.readAPIBody(w, r)
	if status != 0 {
		fail(status, code, msg)
		return
	}
	defer release()
	out, err := a.callMethodAsToken(ctx, t, m, body, commandID(r, t), call)
	if err != nil {
		fail(apiFailure(err))
		return
	}
	call.Outcome = writeJSON(ctx, w, out)
}

// readAPIBody reads a request's body, within maxAPIBody and apiReadBody,
// holding its bytes in the API's budget (maxAPIBodies) until release; or
// answers why it could not, as a refusal's status, code and message. A
// body is held at what its Content-Length says, or the most it may be,
// while it is read, and at its size after.
func (a *App) readAPIBody(w http.ResponseWriter, r *http.Request) (body []byte, release func(), status int, code, msg string) {
	held := int64(maxAPIBody)
	if r.ContentLength >= 0 && r.ContentLength < held {
		held = r.ContentLength
	}
	if !a.apiBodies.take(held) {
		w.Header().Set("Retry-After", "1")
		return nil, nil, http.StatusTooManyRequests, "busy", "the Node is holding as many requests as it may; try again"
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(apiReadBody))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAPIBody))
	if err != nil {
		a.apiBodies.give(held)
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, nil, http.StatusRequestEntityTooLarge, "too_large", "the request is larger than 1 MiB"
		}
		return nil, nil, http.StatusBadRequest, "invalid", "the request could not be read"
	}
	a.apiBodies.give(held - int64(len(body)))
	var once sync.Once
	return body, func() { once.Do(func() { a.apiBodies.give(int64(len(body))) }) }, 0, "", ""
}

// apiWriteTimeout bounds writing one answer: a reader that stops reading
// is cut off; a variable for tests.
var apiWriteTimeout = 30 * time.Second

// writeJSON writes body, JSON, as the answer, within apiWriteTimeout: a
// reader that stops reading does not hold the handler, nor its token's
// slot, and the end of ctx (the token revoked, the call's time up) cuts
// off a write under way. It answers what came of it, as a call's record
// says: "ok", or why the answer did not go.
func writeJSON(ctx context.Context, w http.ResponseWriter, body []byte) string {
	return writeAnswer(ctx, w, http.StatusOK, body, "ok")
}

// writeAnswer writes body, JSON, with status, as writeJSON says, and
// answers what the caller got: outcome if body went, else why it did not.
// A call that ended before its answer was written is answered for why it
// ended, in a short refusal written in a time of its own, never as status
// with nothing after it; one whose caller went away is answered nothing.
func writeAnswer(ctx context.Context, w http.ResponseWriter, status int, body []byte, outcome string) string {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/json")
	if ctx.Err() != nil {
		var code, msg string
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, errTokenRevoked):
			code, msg, status = "unauthenticated", "the call ended: its token was revoked", http.StatusUnauthorized
		case errors.Is(cause, context.DeadlineExceeded):
			code, msg, status = "timeout", "the call took too long", http.StatusGatewayTimeout
		default:
			return "disconnected"
		}
		_ = rc.SetWriteDeadline(time.Now().Add(apiWriteTimeout))
		refusal, _ := json.Marshal(map[string]string{"code": code, "message": msg})
		w.WriteHeader(status)
		if _, err := w.Write(append(refusal, '\n')); err != nil {
			return "cut_off"
		}
		return code
	}
	_ = rc.SetWriteDeadline(time.Now().Add(apiWriteTimeout))
	defer context.AfterFunc(ctx, func() { _ = rc.SetWriteDeadline(time.Now()) })()
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		return "cut_off"
	}
	return outcome
}

// errTokenRevoked is why a call whose token was revoked ended.
var errTokenRevoked = errors.New("the token was revoked")

// deterministic marshals a request the same each time, so a command sent
// again under its key is known for the same.
var deterministic = proto.MarshalOptions{Deterministic: true}

// callAsToken makes m's request, payload, for t: on node, which may only
// be read through this Node, as this Node; else on this Node as the
// token, authorized again, its commands kept by id.
func (a *App) callAsToken(ctx context.Context, t *apppb.Token, m *api.Method, node keywire.NodeID, id [16]byte, payload []byte) ([]byte, error) {
	if node != (keywire.NodeID{}) {
		if err := a.authorizeTokenLevel(ctx, t, m); err != nil {
			return nil, err
		}
		if a.Nodes == nil {
			return nil, &state.Rejection{Code: "unavailable", Message: "this Node reaches no other"}
		}
		cl, err := a.Nodes.Client(ctx, node)
		if err != nil {
			return nil, &state.Rejection{Code: "unavailable", Message: "the session's Node cannot be reached"}
		}
		if m.Kind == apppb.MethodKind_METHOD_KIND_COMMAND {
			return cl.CommandResult(ctx, id, m.Name, payload)
		}
		return cl.Query(ctx, m.Name, payload)
	}
	kind := state.KindQuery
	if m.Kind == apppb.MethodKind_METHOD_KIND_COMMAND {
		kind = state.KindCommand
	}
	return a.srv.Call(withToken(ctx, t), keywire.Peer{Key: tokenPeerKey(t.GetId())}, kind, id, m.Name, payload)
}

// commandID is the id a command goes by: from the caller's
// Idempotency-Key, so a retry runs it once, else a new one.
func commandID(r *http.Request, t *apppb.Token) [16]byte {
	var id [16]byte
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		h := sha256.Sum256([]byte(t.GetId() + "\x00" + k))
		copy(id[:], h[:])
		return id
	}
	_, _ = rand.Read(id[:])
	return id
}

// apiFailure is how err is answered: an HTTP status, a code a client
// acts on, and what it says.
func apiFailure(err error) (int, string, string) {
	var te *tokenError
	var rej *state.Rejection
	var f *state.Failure
	code, msg := "internal", "the call failed"
	switch {
	case errors.As(err, &te):
		code, msg = te.code, te.msg
	case errors.As(err, &rej):
		code, msg = rej.Code, rej.Message
	case errors.As(err, &f):
		code, msg = f.Code, f.Message
	case errors.Is(err, context.DeadlineExceeded):
		code, msg = "timeout", "the call took too long"
	}
	status, ok := apiStatus[code]
	if !ok {
		// A method's own refusal: the request was understood and
		// declined.
		status = http.StatusUnprocessableEntity
	}
	return status, code, msg
}

var apiStatus = map[string]int{
	"unauthenticated": http.StatusUnauthorized,
	"forbidden":       http.StatusForbidden,
	"not_local":       http.StatusForbidden,
	"invalid":         http.StatusBadRequest,
	"not_found":       http.StatusNotFound,
	"conflict":        http.StatusConflict,
	"busy":            http.StatusTooManyRequests,
	"too_large":       http.StatusRequestEntityTooLarge,
	"timeout":         http.StatusGatewayTimeout,
	"unavailable":     http.StatusServiceUnavailable,
	"internal":        http.StatusInternalServerError,
}

// maxErrorMessage bounds what a refusal says: it may name what the caller
// sent.
const maxErrorMessage = 1024

// apiError answers a refusal, with status and as JSON, written as any
// answer is (writeJSON): bounded in time and cut off when ctx ends.
func apiError(ctx context.Context, w http.ResponseWriter, status int, code, msg string) string {
	return writeRefusal(ctx, w, status, code, truncate(msg, maxErrorMessage))
}

// writeRefusal writes the refusal, and answers what the caller got (writeAnswer).
func writeRefusal(ctx context.Context, w http.ResponseWriter, status int, code, msg string) string {
	body, _ := json.Marshal(map[string]string{"code": code, "message": msg})
	return writeAnswer(ctx, w, status, append(body, '\n'), code)
}

// serveOpenAPI answers the API's OpenAPI document as far as token t's
// level reaches.
func (a *App) serveOpenAPI(w http.ResponseWriter, r *http.Request, t *apppb.Token) {
	doc, err := api.OpenAPIFor(t.GetLevel())
	if err != nil {
		apiError(r.Context(), w, http.StatusInternalServerError, "internal", "the document could not be made")
		return
	}
	_ = writeJSON(r.Context(), w, doc)
}
