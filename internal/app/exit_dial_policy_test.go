package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestExitDialPermissionsStayOutsideLenderInvitation(t *testing.T) {
	f := exitHost(t)
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	invitation := &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}
	// An old browser preserves unknown fields from the lender's code.
	unknown := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), f.dialAddresses(t)[0])
	invitation.ProtoReflect().SetUnknown(unknown)
	b, err := proto.Marshal(invitation)
	if err != nil {
		t.Fatal(err)
	}
	legacy := exitQuery{a: caller.app, name: "exit.add"}
	if _, err := legacy.Query(caller.ctx, keywire.Peer{Role: keywire.RoleMember}, b); err == nil || !strings.Contains(err.Error(), "destination refused") {
		t.Fatal("lender's unknown fields granted a dial exception", err)
	}
	request := &apppb.RedeemExit{Invitation: invitation, DialAddresses: f.dialAddresses(t)}
	b, err = proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	explicit := exitQuery{a: caller.app, name: "exit.redeem"}
	if _, err := explicit.Query(caller.ctx, keywire.Peer{Role: keywire.RoleMember}, b); err != nil {
		t.Fatal("borrower's separate permission was refused", err)
	}
}

func TestExitDialChecksResolvedDestinations(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	for _, relay := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "relay"}[relay], func(t *testing.T) {
			var hits atomic.Int32
			web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Error(w, "synthetic destination", http.StatusBadRequest)
			}))
			defer web.Close()
			u, _ := url.Parse(web.URL)
			at := "http://localhost:" + u.Port()
			offer := proto.CloneOf(f.offer)
			offer.Endpoints, offer.Relays = []string{at}, nil
			if relay {
				offer.Endpoints, offer.Relays = nil, []string{"ws" + strings.TrimPrefix(at, "http")}
			}
			conn, err := dialExit(f.ctx, offer, kp, share, nil, nil)
			if conn != nil {
				_ = conn.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "destination refused") || hits.Load() != 0 {
				t.Fatalf("loopback hostname reached: err=%v hits=%d", err, hits.Load())
			}
		})
	}
	conn, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal("explicit destination failed", err)
	}
	defer func() { _ = conn.Close() }()
	cl, err := state.NewClient(conn, state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Query(f.ctx, enginesQuery, nil); err != nil {
		t.Fatal("explicit destination could not serve the Exit", err)
	}
}

func TestExitDialDoesNotFollowRedirect(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "synthetic destination", http.StatusBadRequest)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL+"/ws", http.StatusTemporaryRedirect))
	defer redirect.Close()
	offer := proto.CloneOf(f.offer)
	offer.Endpoints, offer.Relays = []string{redirect.URL}, nil
	// Allow both addresses, so only redirect refusal prevents the second hit.
	conn, err := dialExit(f.ctx, offer, kp, share, nil, exitTestAddresses(t, redirect.URL, target.URL))
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "307") || hits.Load() != 0 {
		t.Fatalf("redirect followed: err=%v hits=%d", err, hits.Load())
	}
}

func TestExitRefreshCannotExpandLocalDialExceptions(t *testing.T) {
	f := exitHost(t)
	caller, other, _, otherNodes := newNodeFixtures(t, withBridges(t))
	if _, err := caller.app.addExit(caller.ctx, &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}, f.dialAddresses(t)); err != nil {
		t.Fatal(err)
	}
	shared, err := caller.app.sharedExits(caller.ctx, keywire.Peer{Role: keywire.RoleOwner, Node: otherNodes.self})
	if err != nil {
		t.Fatal(err)
	}
	var all apppb.SharedExits
	if err := proto.Unmarshal(shared, &all); err != nil {
		t.Fatal(err)
	}
	saved := all.Exits[0]
	if err := other.app.mergeExit(other.ctx, saved); err != nil {
		t.Fatal(err)
	}
	if cl, closeConn, err := other.app.exitClient(other.ctx, saved.Exit.Id); err == nil {
		closeConn()
		t.Fatalf("another Node inherited local dial permission: %v", cl)
	} else if !strings.Contains(err.Error(), "destination refused") {
		t.Fatal("expected the other Node's dial policy to refuse", err)
	}
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "synthetic destination", http.StatusBadRequest)
	}))
	defer target.Close()
	for _, relay := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "relay"}[relay], func(t *testing.T) {
			reach := &apppb.ExitOffer{Endpoints: []string{target.URL}}
			if relay {
				reach.Endpoints, reach.Relays = nil, []string{"ws" + strings.TrimPrefix(target.URL, "http")}
			}
			f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) { return reach, nil }
			// Restore the legitimate listener before asking it for a new address.
			if err := caller.app.srv.Update(caller.ctx, func(tx state.Tx) error {
				e, err := loadExit(tx, saved.Exit.Id)
				if err != nil {
					return err
				}
				e.Host = proto.CloneOf(f.offer)
				return caller.app.saveExit(tx, e, nil)
			}); err != nil {
				t.Fatal(err)
			}
			cl, closeConn, err := caller.app.exitClient(caller.ctx, saved.Exit.Id)
			if err != nil {
				t.Fatal("saved exception did not survive reconnect", err)
			}
			if _, err := cl.Query(caller.ctx, enginesQuery, nil); err != nil {
				t.Fatal(err)
			}
			closeConn()
			if err := caller.app.srv.Update(caller.ctx, func(tx state.Tx) error {
				e, err := loadExit(tx, saved.Exit.Id)
				if err != nil {
					return err
				}
				if !slices.Equal(e.Host.Endpoints, reach.Endpoints) || !slices.Equal(e.Host.Relays, reach.Relays) {
					t.Fatal("test did not persist the lender's address refresh")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, closeConn, err := caller.app.exitClient(caller.ctx, saved.Exit.Id); err == nil {
				closeConn()
				t.Fatal("refreshed address gained an exception")
			} else if !strings.Contains(err.Error(), "destination refused") {
				t.Fatal("expected the refreshed destination to be refused", err)
			}
			if hits.Load() != 0 {
				t.Fatal("lender reached another loopback port")
			}
		})
	}
}

func TestExitDialExceptionsAreBoundedLiterals(t *testing.T) {
	for _, addresses := range [][]string{
		{"localhost:80"}, {"127.0.0.1:0"}, {"0.0.0.0:80"}, {"[::]:80"},
		{"[ff02::1]:80"}, {"[fe80::1%synthetic]:80"}, make([]string, 17),
	} {
		if _, err := exitDialContext(context.Background(), addresses); err == nil {
			t.Fatalf("invalid exception accepted: %v", addresses)
		}
	}
}
