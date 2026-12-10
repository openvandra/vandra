package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/locality"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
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
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	public, err := exitDialContext(ctx, addresses)
	if err != nil {
		return nil, "", err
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
	for _, at := range o.Relays {
		relays = append(relays, func(ctx context.Context) (*keywire.Conn, error) {
			c, err := keywire.DialAnonymousRelay(ctx, "vandra", at, keywire.NetworkID(o.Network), keywire.Key(o.HostKey), kp, token, inviteKey, Domain)
			if err == nil {
				through.Store(c, at)
			}
			return c, err
		})
	}
	c, err := raceExit(public, endpoints, relays)
	if err != nil {
		return c, "", err
	}
	go refuseExitQueries(c)
	via, _ := through.Load(c)
	relay, _ := via.(string)
	return c, relay, nil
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
	b, ok, err := tx.Get(exits, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, forbidden()
	}
	e := &apppb.Exit{}
	return e, proto.Unmarshal(b, e)
}
func (a *App) exitClient(ctx context.Context, id string) (*state.Client, func(), error) {
	ctx, finish, err := a.beginExitCall(ctx)
	if err != nil {
		return nil, nil, err
	}
	success := false
	defer func() {
		if !success {
			finish()
		}
	}()
	var e *apppb.Exit
	var addresses []string
	err = a.update(ctx, func(tx state.Tx) error {
		var err error
		e, err = loadExit(tx, id)
		if err != nil {
			return err
		}
		addresses, err = loadExitDialAddresses(tx, id)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if e.Removed {
		return nil, nil, forbidden()
	}
	kp, err := a.exitKey(id)
	if err != nil {
		return nil, nil, err
	}
	// Every reconnect rebuilds this Node's policy; refreshed lender addresses
	// never grant an exception. Locality is proved independently in dialExit.
	_, err = exitDialContext(ctx, addresses)
	if err != nil {
		return nil, nil, err
	}
	c, via, err := dialExitVia(ctx, e.Host, kp, e.Share, nil, addresses)
	if err != nil {
		return nil, nil, err
	}
	a.noteExitVia(id, via)
	cl, err := state.NewClient(c, state.ClientOptions{})
	if err != nil {
		_ = c.Close()
		return nil, nil, err
	}
	a.refreshExitAddresses(ctx, cl, e)
	refreshCtx, stopRefresh := context.WithCancel(ctx)
	go a.exitAddressesLoop(refreshCtx, cl, e)
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	success = true
	return cl, func() { stopRefresh(); stop(); _ = c.Close(); finish() }, nil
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
