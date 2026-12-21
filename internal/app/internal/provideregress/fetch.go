package provideregress

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/Bowl42/vandra/internal/provider"
)

var (
	ErrDenied      = errors.New("provider fetch denied")
	ErrUnreachable = errors.New("provider unreachable")
)

type ModelsCall struct {
	Entry     Destination
	Authorize func(digest [32]byte, private bool) bool
}

func (dest Destination) Digest(template provider.Template) ([32]byte, error) {
	if template != provider.EndpointModels() || dest.base.Host == "" {
		return [32]byte{}, ErrDenied
	}
	encoded, err := json.Marshal(struct {
		Template provider.Template
		Base     string
		Local    bool
	}{template, dest.base.String(), dest.local})
	if err != nil {
		return [32]byte{}, ErrDenied
	}
	return sha256.Sum256(encoded), nil
}

func (call ModelsCall) Fetch(ctx context.Context, id string) ([]string, error) {
	return call.fetch(ctx, id, net.DefaultResolver.LookupNetIP)
}

func (call ModelsCall) fetch(ctx context.Context, id string, lookup lookupFunc) ([]string, error) {
	template := provider.EndpointModels()
	digest, err := call.Entry.Digest(template)
	if err != nil || id != template.ID || call.Authorize == nil || !call.Authorize(digest, call.Entry.local) {
		return nil, ErrDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	target := call.Entry.base
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String()+template.Path, nil)
	if err != nil {
		return nil, ErrDestination
	}
	request.Header.Set("Accept-Encoding", "identity, gzip")
	transport := http.Transport{
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			ip, err := call.Entry.resolve(ctx, lookup, call.Entry.local)
			if err != nil {
				return nil, err
			}
			if !call.Authorize(digest, call.Entry.local) {
				return nil, ErrDenied
			}
			return new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), target.Port()))
		},
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrDenied) || errors.Is(err, ErrDestination) {
			return nil, ErrDenied
		}
		return nil, ErrUnreachable
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, ErrResponse
	}
	ids, err := projectModels(response)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !call.Authorize(digest, call.Entry.local) {
		return nil, ErrDenied
	}
	return ids, err
}
