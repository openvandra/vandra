package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type countingInviteDevices struct {
	fakeDevices
	calls int
}

func (d *countingInviteDevices) Invite() ([]string, string, time.Time, error) {
	d.calls++
	return []string{"https://invite.example/#call=" + string(rune('0'+d.calls))}, "", time.Unix(1_700_000_000, 0), nil
}

// Resending a result-returning command with the same command ID returns the
// recorded result without running the handler a second time.
func TestResultCommandReplaysRecordedOutcome(t *testing.T) {
	p := newNodePair(t)
	f := newFixture(t)
	devs := &countingInviteDevices{fakeDevices: *newFakeDevices()}
	f.app.Devices = devs

	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "phone", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	devs.stand(mk.Public.String(), "member")
	devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(p.k1.Public) {
		if ctx.Err() != nil {
			t.Fatal("the device did not connect")
		}
		time.Sleep(time.Millisecond)
	}

	id := [16]byte{1, 2, 3, 4}
	first, err := cl.CommandResult(ctx, id, inviteQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := cl.CommandResult(ctx, id, inviteQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	if devs.calls != 1 {
		t.Fatalf("handler ran %d times, want 1", devs.calls)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("replayed result differed: %x vs %x", first, second)
	}
	inv := &apppb.Invite{}
	if err := proto.Unmarshal(first, inv); err != nil {
		t.Fatal(err)
	}
	if len(inv.Links) != 1 || inv.Links[0] != "https://invite.example/#call=1" {
		t.Fatalf("invite links = %v", inv.Links)
	}

	// session.create generates an ID when omitted and returns CreatedSession.
	createArgs, err := proto.Marshal(&apppb.CreateSession{Agent: "gate", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	createdBytes, err := cl.CommandResult(ctx, [16]byte{5, 6, 7, 8}, "session.create", createArgs)
	if err != nil {
		t.Fatal(err)
	}
	created := &apppb.CreatedSession{}
	if err := proto.Unmarshal(createdBytes, created); err != nil {
		t.Fatal(err)
	}
	if !validID(created.GetId()) || !strings.HasSuffix(created.GetUri(), "/sessions/"+created.GetId()) {
		t.Fatalf("unexpected CreatedSession: %+v", created)
	}
}
