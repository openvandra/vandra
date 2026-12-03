package oidc

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type oidcProvider struct {
	issuer, clientID, secret, name string
	subjects                       map[string]bool
	discover                       sync.Mutex
	ready                          atomic.Pointer[oidcConnection]
}

type oidcConnection struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
}

type oidcTransport struct{ http.RoundTripper }

func (t oidcTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, 1<<20)
	}
	return resp, err
}

var oidcHTTP = &http.Client{
	Transport:     oidcTransport{http.DefaultTransport},
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (p *oidcProvider) connect(ctx context.Context, client *http.Client, callback string) (*oidcConnection, error) {
	if ready := p.ready.Load(); ready != nil {
		return ready, nil
	}
	if !p.discover.TryLock() {
		return nil, errors.New("provider discovery in progress")
	}
	defer p.discover.Unlock()
	if ready := p.ready.Load(); ready != nil {
		return ready, nil
	}
	ctx = oidc.ClientContext(ctx, client)
	provider, err := oidc.NewProvider(ctx, p.issuer)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, err
	}
	endpoint := provider.Endpoint()
	for _, raw := range []string{endpoint.AuthURL, endpoint.TokenURL, metadata.JWKS} {
		if _, err := httpsURL(raw); err != nil {
			return nil, err
		}
	}
	c := &oidcConnection{
		oauth:    oauth2.Config{ClientID: p.clientID, ClientSecret: p.secret, RedirectURL: callback, Scopes: []string{oidc.ScopeOpenID}, Endpoint: endpoint},
		verifier: provider.VerifierContext(ctx, &oidc.Config{ClientID: p.clientID}),
	}
	p.ready.Store(c)
	return c, nil
}

func (p *oidcProvider) authorize(ctx context.Context, client *http.Client, code string, f *oidcFlow) bool {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, client), 15*time.Second)
	defer cancel()
	conn := p.ready.Load()
	token, err := conn.oauth.Exchange(ctx, code, oauth2.VerifierOption(f.verifier))
	if err != nil {
		return false
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return false
	}
	id, err := conn.verifier.Verify(ctx, raw)
	if err != nil || id.IssuedAt.IsZero() || id.IssuedAt.After(time.Now().Add(30*time.Second)) || id.Issuer != p.issuer || id.Nonce != f.nonce || !p.subjects[id.Subject] {
		return false
	}
	f.subject = id.Subject
	var claims struct {
		AuthorizedParty string `json:"azp"`
	}
	return id.Claims(&claims) == nil && len(id.Audience) == 1 &&
		(claims.AuthorizedParty == "" || claims.AuthorizedParty == p.clientID)
}
