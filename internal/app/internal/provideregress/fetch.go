package provideregress

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/provider"
)

var (
	ErrDenied      = errors.New("provider fetch denied")
	ErrUnreachable = errors.New("provider unreachable")
)

type ModelsCall struct {
	Entry     Destination
	Authorize func(digest [32]byte, private bool) bool
}

func (call ModelsCall) Fetch(ctx context.Context, id string) ([]string, error) {
	return call.fetch(ctx, id, net.DefaultResolver.LookupNetIP)
}

func (call ModelsCall) fetch(ctx context.Context, id string, lookup lookupFunc) ([]string, error) {
	item, err := call.Entry.approve(provider.EndpointModels())
	if err != nil || id != item.template.ID || call.Authorize == nil {
		return nil, ErrDenied
	}
	var pool connectionPool
	defer pool.close()
	result, err := pool.fetch(ctx, lookup, call.Entry, item, nil, "", func() bool { return call.Authorize(item.digest, call.Entry.local) })
	if err != nil {
		return nil, err
	}
	var ids []string
	if json.Unmarshal(result.Projection, &ids) != nil {
		return nil, ErrResponse
	}
	return ids, nil
}

type FetchResult struct {
	Status     int             `json:"status"`
	Projection json.RawMessage `json:"projection"`
}

type connectionPool struct {
	mu          sync.Mutex
	destination Destination
	address     string
	transport   *http.Transport
}

func (pool *connectionPool) close() {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.transport != nil {
		pool.transport.CloseIdleConnections()
		pool.transport = nil
	}
}

type dialCheck struct{}

func (pool *connectionPool) forAddress(dest Destination, address string) *http.Transport {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.transport != nil {
		if pool.destination == dest && pool.address == address {
			return pool.transport
		}
		pool.transport.CloseIdleConnections()
	}
	pool.destination = dest
	pool.address = address
	pool.transport = &http.Transport{
		MaxResponseHeaderBytes: 64 << 10, MaxIdleConns: 4, IdleConnTimeout: time.Minute,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if !ctx.Value(dialCheck{}).(func() bool)() {
				return nil, ErrDenied
			}
			return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp", address)
		},
	}
	return pool.transport
}

func (pool *connectionPool) fetch(parent context.Context, lookup lookupFunc, dest Destination, item approved, vars map[string]string, key string, authorize func() bool) (FetchResult, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	target, err := dest.expand(item.template, vars)
	if err != nil || !authorize() {
		return FetchResult{}, ErrDenied
	}
	ip, err := dest.resolve(ctx, lookup, dest.local)
	if err != nil {
		if errors.Is(err, ErrDestination) {
			return FetchResult{}, ErrDenied
		}
		return FetchResult{}, err
	}
	var denied atomic.Bool
	allowed := func() bool { return !denied.Load() && ctx.Err() == nil && authorize() }
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if !allowed() {
			denied.Store(true)
			_ = info.Conn.Close()
		}
	}}
	requestCtx := httptrace.WithClientTrace(context.WithValue(ctx, dialCheck{}, allowed), trace)
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target, nil)
	if err != nil {
		return FetchResult{}, ErrDestination
	}
	request.Header.Set("Accept-Encoding", "identity, gzip")
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	transport := pool.forAddress(dest, net.JoinHostPort(ip.String(), dest.base.Port()))
	response, err := transport.RoundTrip(request)
	if err != nil {
		if ctx.Err() != nil {
			return FetchResult{}, ctx.Err()
		}
		if denied.Load() || errors.Is(err, ErrDenied) {
			return FetchResult{}, ErrDenied
		}
		return FetchResult{}, ErrUnreachable
	}
	defer func() { _ = response.Body.Close() }()
	secret := encodings(key)
	body, err := readBody(response, secret)
	if err == ErrReflected {
		return FetchResult{}, err
	}
	if ctx.Err() != nil {
		return FetchResult{}, ctx.Err()
	}
	if err != nil || response.StatusCode >= 300 && response.StatusCode < 400 || (item.project.models != "" && response.StatusCode != 200) {
		return FetchResult{}, ErrResponse
	}
	projection, err := item.project.apply(body, secret)
	if err != nil {
		return FetchResult{}, err
	}
	if !allowed() {
		return FetchResult{}, ErrDenied
	}
	return FetchResult{response.StatusCode, projection}, nil
}
