package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/locality"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

const exits = "exits"

var exitGrantMarker = []byte(exit.GrantMarker)

const maxExits = 32

func checkExitAddress(o *apppb.ExitOffer) error {
	if o == nil || len(o.Network) != 32 || len(o.HostKey) != 32 || !keywire.ValidName(o.Name) {
		return invalid("invalid Exit address")
	}
	if err := (exit.Addresses{Endpoints: o.Endpoints, Relays: o.Relays}).Validate(); err != nil {
		return invalid(err.Error())
	}
	return nil
}

func checkExitOffer(o *apppb.ExitOffer, kind keywire.TokenKind) (keywire.Token, error) {
	if err := checkExitAddress(o); err != nil {
		return keywire.Token{}, err
	}
	t, err := keywire.VerifyToken(o.Invite, keywire.NetworkID(o.Network), time.Now(), Domain)
	if err != nil || t.Kind != kind || t.NodeKey != keywire.Key(o.HostKey) || !bytes.Equal(t.Grant, exitGrantMarker) {
		return keywire.Token{}, invalid("invalid or expired Exit offer")
	}
	return t, nil
}

func dialExit(ctx context.Context, o *apppb.ExitOffer, kp keywire.Keypair, token []byte, inviteKey ed25519.PrivateKey, addresses []string) (*keywire.Conn, error) {
	c, _, err := dialExitVia(ctx, o, kp, token, inviteKey, addresses)
	return c, err
}

// dialExitVia dials as dialExit does, and says which relay the connection
// goes through; empty when it goes direct.
func dialExitVia(ctx context.Context, o *apppb.ExitOffer, kp keywire.Keypair, token []byte, inviteKey ed25519.PrivateKey, addresses []string) (*keywire.Conn, string, error) {
	c, path, err := dialExitRanked(ctx, o, kp, token, inviteKey, addresses, nil)
	return c, path.via, err
}

type exitPath struct {
	via   string
	reach []byte
}

func dialExitRanked(ctx context.Context, o *apppb.ExitOffer, kp keywire.Keypair, token []byte, inviteKey ed25519.PrivateKey, addresses []string, quality *exitQuality) (*keywire.Conn, exitPath, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	public, err := exitDialContext(ctx, addresses)
	if err != nil {
		return nil, exitPath{}, err
	}
	// A proved LAN path races the advertised paths without inheriting their
	// public-destination restriction; its own proof and caller policy still apply.
	endpoints := []exitDialAttempt{func(attempt context.Context) (*keywire.Conn, error) {
		localCtx, stopLocal := context.WithCancel(ctx)
		defer stopLocal()
		stopAttempt := context.AfterFunc(attempt, stopLocal)
		defer stopAttempt()
		discovery, stopDiscovery := context.WithTimeout(localCtx, 150*time.Millisecond)
		proof, err := locality.Find(discovery, Domain, keywire.NetworkID(o.Network), keywire.Key(o.HostKey))
		stopDiscovery()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errExitDiscovery, err)
		}
		share := token
		if len(inviteKey) != 0 {
			share = nil
		}
		return proof.DialAnonymous(localCtx, "vandra", kp, share)
	}}
	var relays []exitDialAttempt
	for _, endpoint := range o.Endpoints {
		at := strings.TrimRight(endpoint, "/")
		at = strings.Replace(strings.Replace(at, "https://", "wss://", 1), "http://", "ws://", 1)
		if !strings.HasSuffix(at, "/ws") {
			at += "/ws"
		}
		endpoints = append(endpoints, func(ctx context.Context) (*keywire.Conn, error) {
			share := token
			if len(inviteKey) != 0 {
				share = nil
			}
			return keywire.DialAnonymous(ctx, "vandra", at, keywire.NetworkID(o.Network), keywire.Key(o.HostKey), kp, share, Domain)
		})
	}
	// through is the relay each connection made through one went through.
	var through sync.Map
	relaysByRank := slices.Clone(o.Relays)
	preferred := ""
	if quality != nil {
		preferred = quality.preferred(o.Relays, time.Now())
		if i := slices.Index(relaysByRank, preferred); i > 0 {
			relaysByRank[0], relaysByRank[i] = relaysByRank[i], relaysByRank[0]
		}
	}
	for _, at := range relaysByRank {
		relays = append(relays, func(ctx context.Context) (*keywire.Conn, error) {
			// Give recent measurements a bounded head start. Direct paths
			// still race immediately and a stale preference cannot block fallback.
			if preferred != "" && at != preferred {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(750 * time.Millisecond):
				}
			}
			c, err := keywire.DialAnonymousRelay(ctx, "vandra", at, keywire.NetworkID(o.Network), keywire.Key(o.HostKey), kp, token, inviteKey, Domain)
			if err != nil {
				if quality != nil {
					quality.missed(ctx, at, err)
				}
				return nil, err
			}
			path := exitPath{via: at}
			if quality != nil {
				cl, err := state.NewClient(c, state.ClientOptions{})
				if err != nil {
					_ = c.Close()
					return nil, err
				}
				// A handshake alone cannot qualify a path that misses its reply.
				path.reach, err = quality.probe(ctx, at, cl)
				if err != nil {
					_ = c.Close()
					return nil, err
				}
			}
			through.Store(c, path)
			return c, nil
		})
	}
	c, err := raceExit(public, endpoints, relays)
	if err != nil {
		return c, exitPath{}, err
	}
	go refuseExitQueries(c)
	via, _ := through.Load(c)
	path, _ := via.(exitPath)
	return c, path, nil
}

func (a *App) exitKeyPath(id string) string { return filepath.Join(a.Secrets, "exits", id) }
func (a *App) exitKey(id string) (keywire.Keypair, error) {
	b, err := os.ReadFile(a.exitKeyPath(id))
	if err != nil {
		return keywire.Keypair{}, err
	}
	private, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return keywire.Keypair{}, err
	}
	return keywire.Keypair{Private: [32]byte(b), Public: keywire.Key(private.PublicKey().Bytes())}, nil
}
func loadExit(tx state.Tx, id string) (*apppb.Exit, error) {
	e, err := findExit(tx, id)
	if err == nil && e == nil {
		return nil, forbidden()
	}
	return e, err
}

func findExit(tx state.Tx, id string) (*apppb.Exit, error) {
	b, ok, err := tx.Get(exits, id)
	if err != nil || !ok {
		return nil, err
	}
	e := &apppb.Exit{}
	return e, proto.Unmarshal(b, e)
}
func (a *App) exitClient(ctx context.Context, id string) (*state.Client, func(), error) {
	lease, err := a.acquireExit(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return lease.client, lease.release, nil
}

func refuseExitQueries(c *keywire.Conn) {
	go func() {
		for {
			st, err := c.AcceptStream(context.Background())
			if err != nil {
				return
			}
			st.Reset(keywire.CodeCancel)
		}
	}()
	for {
		st, _, err := c.AcceptExtensionStream(context.Background())
		if err != nil {
			return
		}
		st.Reset(keywire.CodeCancel)
	}
}
