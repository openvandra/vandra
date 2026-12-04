package exit

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/Bowl42/keywire/go"
)

// Addresses is the only host information a redeemed grantee may refresh.
type Addresses struct {
	Endpoints []string `json:"endpoints"`
	Relays    []string `json:"relays"`
}

func (a Addresses) Validate() error {
	if len(a.Endpoints)+len(a.Relays) == 0 || len(a.Endpoints)+len(a.Relays) > 16 {
		return errors.New("invalid Exit addresses")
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
	a := Addresses{Endpoints: reach.Endpoints, Relays: reach.Relays}
	if err := a.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(a)
}
