package node

import (
	"errors"
	"os/user"
	"reflect"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestSeedNetworkName(t *testing.T) {
	for _, flag := range []string{"Chosen name", ""} {
		t.Run(flag, func(t *testing.T) {
			id := testEndpointPublisher(t).id
			defaultName := func() string {
				return defaultNetworkName(&user.User{Name: "  Taylor Example \nignored", Username: "taylor"}, "host")
			}
			if err := seedNetworkName(id, flag, defaultName); err != nil {
				t.Fatal(err)
			}
			want := flag
			if want == "" {
				want = "Taylor Example"
			}
			if name, ok := id.Roster.NetworkName(); !ok || name != want {
				t.Fatalf("name = %q, %v; want %q", name, ok, want)
			}
			if !id.Roster.Pristine(id.Signer.Public(), id.Keypair.Public) {
				t.Fatal("seeding prevents a fresh Node from joining")
			}
			before := id.Roster.Records()
			if err := seedNetworkName(id, "Replacement", func() string { t.Fatal("looked up existing name"); return "" }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, id.Roster.Records()) {
				t.Fatal("startup overwrote an existing name")
			}
		})
	}
	// A joined owner must not seed the Network before it learns its name.
	genesis := testEndpointPublisher(t).id
	joined := genesis
	joined.Signer = keywire.NewSigner([32]byte{74})
	joined.Keypair.Public = keywire.Key{74}
	if err := joined.Roster.Grant(genesis.Signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: joined.Signer.Public(), Noise: joined.Keypair.Public, Name: "Joined"}); err != nil {
		t.Fatal(err)
	}
	if err := seedNetworkName(joined, "Wrong", func() string { t.Fatal("looked up non-genesis default"); return "" }); err != nil {
		t.Fatal(err)
	}
	if _, named := joined.Roster.NetworkName(); named {
		t.Fatal("non-genesis Node seeded a name")
	}
	if err := (networkSettings{joined}).RenameNetwork("Renamed"); err != nil {
		t.Fatal(err)
	}
	if name, _ := joined.Roster.NetworkName(); name != "Renamed" {
		t.Fatal("rename answered before the name entered the roster")
	}
	if err := joined.Roster.RemoveOwner(genesis.Signer, joined.Signer.Public()); err != nil {
		t.Fatal(err)
	}
	if err := (networkSettings{joined}).RenameNetwork("Wrong"); !errors.Is(err, app.ErrNetworkUnavailable) {
		t.Fatalf("removed owner rename: %v", err)
	}
}

func TestDefaultNetworkNameFallbacks(t *testing.T) {
	for _, tc := range []struct {
		account    *user.User
		host, want string
	}{
		{&user.User{Name: " \nsecond line", Username: " account "}, "host", "account"},
		{&user.User{}, " host ", "host"},
		{nil, "host", "host"},
		{nil, "", "Network"},
		{&user.User{Name: "\x00" + strings.Repeat("界", 22)}, "host", strings.Repeat("界", 21)},
	} {
		got := defaultNetworkName(tc.account, tc.host)
		if got != tc.want || !keywire.ValidName(got) {
			t.Fatalf("default = %q, want %q", got, tc.want)
		}
	}
}
