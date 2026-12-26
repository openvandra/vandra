package exit

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"

	"github.com/openvandra/keywire/go"
)

// Addresses is the only host information a redeemed grantee may refresh:
// where the Exit is, and the name of the machine lending it.
type Addresses struct {
	Endpoints []string `json:"endpoints"`
	Relays    []string `json:"relays"`
	// Name is empty until the Exit has one.
	Name string `json:"name,omitempty"`
}

func (a Addresses) Validate() error {
	if a.Name != "" && !keywire.ValidName(a.Name) {
		return errors.New("invalid Exit name")
	}
	if len(a.Endpoints)+len(a.Relays) == 0 || len(a.Endpoints)+len(a.Relays) > 16 {
		return errors.New("invalid Exit addresses")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(a.Relays)))) != len(a.Relays) {
		return errors.New("duplicate Exit relay")
	}
	for _, relay := range a.Relays {
		if !keywire.ValidEndpoint(relay) {
			return errors.New("invalid Exit relay")
		}
	}
	for _, group := range [][]string{a.Endpoints, a.Relays} {
		for _, at := range group {
			u, err := url.Parse(at)
			if err != nil || len(at) > 2048 || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "wss" && u.Scheme != "ws") {
				return errors.New("invalid Exit address")
			}
		}
	}
	return nil
}

// ReachQuery accepts only an active grant, even when called outside State.
type ReachQuery struct{ Host *Host }

func (q ReachQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if len(args) != 0 {
		return nil, refused()
	}
	if err := q.Host.Peer(peer); err != nil {
		return nil, err
	}
	reach, err := q.Host.Reach()
	if err != nil {
		return nil, err
	}
	a := Addresses{Endpoints: reach.Endpoints, Relays: reach.Relays, Name: q.Host.Name()}
	if err := a.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(a)
}

// ShareQuery gives a borrower holding an active grant its share signed
// again, ending as the grant now does.
type ShareQuery struct{ Host *Host }

func (q ShareQuery) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if len(args) != 0 {
		return nil, refused()
	}
	return q.Host.Renew(peer)
}
