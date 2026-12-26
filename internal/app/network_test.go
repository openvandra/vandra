package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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

func TestRenameNodeValidation(t *testing.T) {
	var renamed string
	a := &App{RenameNode: func(s string) error { renamed = s; return nil }}
	rename := func(name string) error {
		args, _ := proto.Marshal(&apppb.RenameNode{Name: name})
		_, err := a.renameNode(context.Background(), keywire.Peer{}, args)
		return err
	}
	for _, name := range []string{"  ", "x\ny", strings.Repeat("界", 22), "node.LOCAL"} {
		if err := rename(name); rejected(err) != "invalid" || renamed != "" {
			t.Fatalf("invalid name %q: %v", name, err)
		}
	}
	if err := rename("  Build machine  "); err != nil || renamed != "Build machine" {
		t.Fatalf("renamed %q: %v", renamed, err)
	}
	a.RenameNode = func(string) error { return fmt.Errorf("publish: %w", ErrNetworkUnavailable) }
	if err := rename("Builder"); rejected(err) != "unavailable" || !errors.Is(err, ErrNetworkUnavailable) {
		t.Fatalf("lost ownership rejection: %v", err)
	}
}

func TestRenameNodeCanRefreshExitPolicy(t *testing.T) {
	f := newFixture(t)
	f.app.Devices = permanentDevices{newFakeDevices()}
	f.app.RenameNode = func(string) error {
		// A hosted Exit reads policy in its own transaction. Bound the wait
		// so a regression releases the command transaction during cleanup.
		done := make(chan int, 1)
		go func() { done <- len(f.app.ExitPolicy(f.ctx)) }()
		select {
		case n := <-done:
			if n == 0 {
				return errors.New("missing Exit policy")
			}
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("rename blocked the Exit policy transaction")
		}
	}
	args, _ := proto.Marshal(&apppb.RenameNode{Name: "Builder"})
	if _, err := f.srv.Call(f.ctx, peerOf(1, keywire.RoleMember), state.KindCommand, [16]byte{1}, "node.rename", args); err != nil {
		t.Fatal(err)
	}
}
