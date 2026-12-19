package app

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// RelayStatus is one of the Network's relays as "vandra relays" lists it.
type RelayStatus struct {
	Host       string `json:"host"`
	Cloudflare bool   `json:"cloudflare,omitempty"`
	// Networks are the other Networks a Worker serves.
	Networks  []string `json:"networks,omitempty"`
	Connected bool     `json:"connected"`
	RTTMs     int64    `json:"rtt_ms,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// relaysControl answers "relays", "relays add <url>", "relays remove
// <url>", "relays allow <url> <network>" and "relays disallow <url>
// <network>", the URL normalized by the command. A change becomes the
// Network's list, as one made in Settings does.
func (a *App) relaysControl(f []string) (string, error) {
	if a.Relays == nil {
		return "", errors.New("this Node manages no relay settings")
	}
	switch {
	case len(f) == 1:
		return asJSON(relayStatuses(a.Relays.RelaysInfo()), nil)
	case len(f) == 3 && f[1] == "add":
		if err := boundRelays([]string{f[2]}); err != nil {
			return "", err
		}
		_, err := a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) {
			if slices.Contains(held.URLs, f[2]) {
				return held, false, nil
			}
			if len(held.URLs) >= MaxRelays {
				return held, false, fmt.Errorf("the Network already has %d relays", MaxRelays)
			}
			held.URLs = append(slices.Clone(held.URLs), f[2])
			return held, true, nil
		})
		return relaysChange(err, "added "+RelayHost(f[2]))
	case len(f) == 3 && f[1] == "remove":
		_, err := a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) {
			i := slices.Index(held.URLs, f[2])
			if i < 0 {
				return held, false, fmt.Errorf("%s is not one of the Network's relays", RelayHost(f[2]))
			}
			held.URLs = slices.Delete(slices.Clone(held.URLs), i, i+1)
			return held, true, nil
		})
		return relaysChange(err, "removed "+RelayHost(f[2]))
	case len(f) == 4 && (f[1] == "allow" || f[1] == "disallow"):
		allow := f[1] == "allow"
		err := a.allowNetwork(f[2], f[3], allow)
		done := "the relay serves " + f[3] + " too"
		if !allow {
			done = "the relay no longer serves " + f[3]
		}
		return relaysChange(err, done)
	}
	return "", errors.New("unknown request")
}

func relaysChange(err error, done string) (string, error) {
	if errors.Is(err, ErrRelaysFixed) {
		return "", errors.New("this Node's relays were given when it started; change its --relay flags instead")
	}
	return done, err
}

func relayStatuses(info RelaysInfo) []RelayStatus {
	list := make([]RelayStatus, 0, len(info.URLs))
	for _, url := range info.URLs {
		s := RelayStatus{Host: RelayHost(url)}
		c, ok := info.Cloudflare[url]
		s.Cloudflare, s.Networks = ok, c.Networks
		for _, st := range info.States {
			if st.URL == url {
				s.Connected, s.Error = st.Connected, RelayDiagnostic(st.LastError)
				s.RTTMs = (st.RTT + time.Millisecond - 1).Milliseconds()
			}
		}
		list = append(list, s)
	}
	return list
}
