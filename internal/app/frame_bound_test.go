package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/groupnet"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestFrameBoundDefaultClient(t *testing.T) {
	_, _, one, two := newNodeFixtures(t)
	client, err := state.NewClient(state.ForPeer(one.net, one.key), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	info, err := client.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := state.FrameBound(state.DefaultLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Node frame bound %d, default client %d, query arguments %d", info.FrameBound, bound, info.Limits.MaxQueryArgs)
	if info.FrameBound > bound || info.FrameBound > 564579 || info.Limits.MaxQueryArgs != maxConsensusArgs {
		t.Fatalf("frame bound %d, query arguments %d", info.FrameBound, info.Limits.MaxQueryArgs)
	}
	peer, err := one.Client(ctx, two.self)
	if err != nil {
		t.Fatal(err)
	}
	args := mustMarshal(&apppb.ConsensusMessages{Messages: [][]byte{
		make([]byte, groupnet.MaxMessage), make([]byte, groupnet.MaxBatch-groupnet.MaxMessage),
	}})
	var failure *state.Failure
	if _, err := peer.Query(ctx, consensusRecvQuery, args); !errors.As(err, &failure) || failure.Code != "unavailable" {
		t.Fatalf("registered receiver without a group: %v", err)
	}
}

type frameGuests struct{}

func (frameGuests) Accept(context.Context, keywire.AcceptRequest) ([]byte, error) {
	return nil, keywire.ErrRefused
}

func (frameGuests) Admit([16]byte, keywire.Grantee) ([]byte, time.Time, bool) {
	return []byte("test"), time.Time{}, true
}

func TestFrameBoundRemote(t *testing.T) {
	if os.Getenv("VANDRA_TEST_REMOTE") == "" {
		t.Skip("set VANDRA_TEST_REMOTE=1 with the workspace dependencies installed")
	}
	p := newNodePair(t)
	srv := openState(New(), memStore())
	defer func() { _ = srv.Close() }()
	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv.Extension()},
		Guests: frameGuests{}, AnonymousGuestsOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(node)
	defer server.Close()
	defer func() { _ = node.Close() }()
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{url}}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"member", "guest"} {
		t.Run(role, func(t *testing.T) {
			device, err := keywire.GenerateKeypair()
			if err != nil {
				t.Fatal(err)
			}
			private, err := ecdh.X25519().NewPrivateKey(device.Private[:])
			if err != nil {
				t.Fatal(err)
			}
			key, err := x509.MarshalPKCS8PrivateKey(private)
			if err != nil {
				t.Fatal(err)
			}
			expires := time.Now().Add(time.Hour)
			var share []byte
			if role == "guest" {
				share, err = node.SignShare([16]byte{1}, keywire.Grantee{ID: device.Public, Anonymous: true}, []byte("test"), expires)
			} else {
				err = p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: device.Public, Name: role, Expires: expires})
			}
			if err != nil {
				t.Fatal(err)
			}
			input, err := json.Marshal(map[string]any{
				"url": url, "network": p.network[:], "remote": p.k1.Public[:], "records": p.roster.Records(),
				"key": key, "public": device.Public[:], "share": share,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", "../../packages/app/src/frameBound.interop.ts")
			cmd.Stdin = bytes.NewReader(input)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s Remote: %v\n%s", role, err, out)
			}
		})
	}
}
