package app

import (
	"context"
	"slices"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Each caller reads the catalogue as far as it may use it: a guest only
// what its share reaches, a device not what only Nodes call.
func TestCatalogueShowsEachCallerWhatItMayUse(t *testing.T) {
	a := &App{Nodes: &testNodes{other: NodeInfo{ID: keywire.NodeID{2}}}}
	read := func(peer keywire.Peer) (methods, surfaces []string) {
		b, err := catalogue{a}.Query(context.Background(), peer, nil)
		if err != nil {
			t.Fatal(err)
		}
		var set descriptorpb.FileDescriptorSet
		if err := proto.Unmarshal(b, &set); err != nil {
			t.Fatal(err)
		}
		for _, f := range set.GetFile() {
			for _, s := range f.GetService() {
				for _, m := range s.GetMethod() {
					methods = append(methods, proto.GetExtension(m.GetOptions(), apppb.E_Method).(*apppb.Method).GetName())
				}
				for _, d := range proto.GetExtension(s.GetOptions(), apppb.E_Surface).([]*apppb.Surface) {
					surfaces = append(surfaces, d.GetName())
				}
			}
		}
		return methods, surfaces
	}
	for _, c := range []struct {
		peer               keywire.Peer
		has, hasNot        []string
		surface, noSurface string
	}{
		{peerOf(1, keywire.RoleMember), []string{"session.create", "api.catalogue"}, []string{"provider.pull", "message.deliver"}, "sessions", "share/"},
		{keywire.Peer{Role: keywire.RoleOwner, Node: keywire.NodeID{2}}, []string{"provider.pull", "session.list"}, []string{"session.create"}, "transcript/", "sessions"},
		{keywire.Peer{Role: keywire.RoleGuest, Guest: &keywire.GuestPeer{}}, []string{"session.send", "file.find"}, []string{"session.create", "session.list"}, "share/", "sessions"},
	} {
		methods, surfaces := read(c.peer)
		for _, n := range c.has {
			if !slices.Contains(methods, n) {
				t.Errorf("%v: %s missing", c.peer.Role, n)
			}
		}
		for _, n := range c.hasNot {
			if slices.Contains(methods, n) {
				t.Errorf("%v: %s shown", c.peer.Role, n)
			}
		}
		if !slices.Contains(surfaces, c.surface) || slices.Contains(surfaces, c.noSurface) {
			t.Errorf("%v: surfaces %v", c.peer.Role, surfaces)
		}
	}
	if _, err := (catalogue{a}).Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner, Node: keywire.NodeID{9}}, nil); err == nil {
		t.Fatal("an owner of another Network read the catalogue")
	}
}
