package app

import (
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

// A relay Worker may serve other Networks besides this one, as one whose
// Exit this Network borrows or lends: their ids are kept with the Worker's
// source in the Network's list, so that every deploy of it, by whichever
// Node holds the token, serves them.
const (
	// MaxWorkerNetworks bounds the other Networks a Worker serves.
	MaxWorkerNetworks = 32
	// maxListNetworks bounds them over the whole list, which another Node
	// answers in one query.
	maxListNetworks = 256
)

var networkHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CheckWorkerNetworks checks the other Networks of each Worker: distinct
// ids of 64 lowercase hex digits, within the bounds.
func CheckWorkerNetworks(cloudflare map[string]CloudflareSource) error {
	total := 0
	for _, c := range cloudflare {
		if len(c.Networks) > MaxWorkerNetworks {
			return fmt.Errorf("a relay Worker serves at most %d other Networks", MaxWorkerNetworks)
		}
		for i, n := range c.Networks {
			if !networkHex.MatchString(n) || slices.Contains(c.Networks[:i], n) {
				return errors.New("a relay Worker's other Networks must be distinct ids of 64 lowercase hex digits")
			}
		}
		total += len(c.Networks)
	}
	if total > maxListNetworks {
		return fmt.Errorf("the relay Workers serve at most %d other Networks in all", maxListNetworks)
	}
	return nil
}

// workerNetworks are the Networks the Worker in account named script
// serves: this one, then the others its source in the list names.
func (a *App) workerNetworks(account, script string) []string {
	self, _ := a.Nodes.Self()
	own := hex.EncodeToString(self[:])
	networks := []string{own}
	for _, c := range a.Relays.RelaysInfo().Cloudflare {
		if c.Account == account && c.Script == script {
			for _, n := range c.Networks {
				if n != own && !slices.Contains(networks, n) {
					networks = append(networks, n)
				}
			}
		}
	}
	return networks
}

// workerNetworksMoved has the Worker checked, and deployed again, when the
// other Networks of one changed from held to now.
func (a *App) workerNetworksMoved(held, now SharedRelays) {
	for _, m := range []map[string]CloudflareSource{held.Cloudflare, now.Cloudflare} {
		for url := range m {
			if !slices.Equal(held.Cloudflare[url].Networks, now.Cloudflare[url].Networks) {
				signal(a.cf.poke)
				return
			}
		}
	}
}

// allowNetwork lets the Network whose id is network register at the
// Worker at url, or, if !allow, no longer.
func (a *App) allowNetwork(url, network string, allow bool) error {
	if !networkHex.MatchString(network) {
		return errors.New("a Network id is 64 lowercase hex digits")
	}
	if a.Nodes == nil {
		return errors.New("this Node deploys no relay Worker")
	}
	self, _ := a.Nodes.Self()
	if network == hex.EncodeToString(self[:]) {
		return errors.New("the relay serves this Network already")
	}
	_, err := a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) {
		c, ok := held.Cloudflare[url]
		if !ok {
			return held, false, fmt.Errorf("%s is not one of the Network's relay Workers", RelayHost(url))
		}
		if slices.Contains(c.Networks, network) == allow {
			return held, false, nil
		}
		if allow {
			c.Networks = append(slices.Clone(c.Networks), network)
		} else {
			c.Networks = slices.DeleteFunc(slices.Clone(c.Networks), func(n string) bool { return n == network })
		}
		next := SharedRelays{URLs: held.URLs, Cloudflare: maps.Clone(held.Cloudflare)}
		next.Cloudflare[url] = c
		if err := CheckWorkerNetworks(next.Cloudflare); err != nil {
			return held, false, err
		}
		return next, true, nil
	})
	return err
}
