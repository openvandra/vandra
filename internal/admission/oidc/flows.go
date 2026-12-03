package oidc

import (
	"maps"
	"time"
)

func (a *oidcPairing) save(key string, f oidcFlow) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.flows, func(_ string, v oidcFlow) bool { return !now.Before(v.expires) })
	if len(a.flows) >= maxOIDCFlows {
		return false
	}
	a.flows[key] = f
	return true
}

func (a *oidcPairing) take(key string, match func(oidcFlow) bool) (oidcFlow, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.flows[key]
	if !ok || !time.Now().Before(f.expires) || !match(f) {
		return oidcFlow{}, false
	}
	delete(a.flows, key)
	return f, true
}

func (a *oidcPairing) wasConsumed(state string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.consumed[state])
}

func (a *oidcPairing) consume(state string, expires time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(a.consumed, func(_ string, expiry time.Time) bool { return !now.Before(expiry) })
	if _, ok := a.consumed[state]; ok || len(a.consumed) >= maxOIDCFlows || !now.Before(expires) {
		return false
	}
	a.consumed[state] = expires
	return true
}
