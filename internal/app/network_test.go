package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type testNetwork struct {
	name string
	err  error
}

func (n *testNetwork) RenameNetwork(name string) error {
	n.name = name
	return n.err
}

func TestNetworkRename(t *testing.T) {
	n := &testNetwork{}
	h := networkRename{&App{Network: n}}
	for _, name := range []string{"", "name\n", "name\u0085", strings.Repeat("界", 22)} {
		args, _ := proto.Marshal(&apppb.RenameNetwork{Name: name})
		_, err := h.Query(context.Background(), keywire.Peer{Role: keywire.RoleMember}, args)
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != "invalid" || n.name != "" {
			t.Fatalf("invalid name %q reached signer: %v", name, err)
		}
	}
	if _, err := h.Query(context.Background(), keywire.Peer{}, []byte{0xff}); err == nil {
		t.Fatal("malformed query accepted")
	}
	args, _ := proto.Marshal(&apppb.RenameNetwork{Name: "Taylor Example"})
	for _, role := range []keywire.Role{keywire.RoleMember, keywire.RoleOwner} {
		if _, err := h.Query(context.Background(), keywire.Peer{Role: role}, args); err != nil || n.name != "Taylor Example" {
			t.Fatalf("member rename: %v", err)
		}
	}
	n.err = ErrNetworkUnavailable
	for _, a := range []*App{{Network: n}, {}} {
		_, err := (networkRename{a}).Query(context.Background(), keywire.Peer{}, args)
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != "unavailable" {
			t.Fatalf("non-owner rename: %v", err)
		}
	}
}
