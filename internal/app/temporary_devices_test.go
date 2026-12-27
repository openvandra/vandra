package app

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func peerOf(fill byte, role keywire.Role) keywire.Peer {
	var k keywire.Key
	for i := range k {
		k[i] = fill
	}
	return keywire.Peer{Key: k, Role: role}
}

func (f *fixture) doAs(peer keywire.Peer, name string, m proto.Message) error {
	payload, err := proto.Marshal(m)
	if err != nil {
		f.t.Fatal(err)
	}
	return asKeywire(f.app, peer, state.KindCommand, name, func() error {
		if name == "router.save" {
			_, err := f.app.saveRouter(f.ctx, peer, payload)
			return err
		}
		if name == "session.update" {
			return f.app.updateCommandUnlocked(f.ctx, state.UnlockedCall{Name: name, Peer: peer, Payload: payload})
		}
		return f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.commands()[name](f.ctx, state.Call{Peer: peer, Payload: payload, Tx: tx})
		})
	})
}

func rejected(err error) string {
	var r *state.Rejection
	if errors.As(err, &r) {
		return r.Code
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// Only a device that is not temporary may keep a temporary one, while it
// has not lapsed: not the temporary device itself.
func TestKeepTemporaryDevice(t *testing.T) {
	f := newFixture(t)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	full, phone, other, lapsed := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember), peerOf(3, keywire.RoleMember), peerOf(4, keywire.RoleMember)
	kept := peerOf(5, keywire.RoleMember)
	d.stand(full.Key.String(), "member")
	d.stand(kept.Key.String(), "member")
	d.stand(phone.Key.String(), "temporary")
	d.stand(other.Key.String(), "temporary")
	guest := peerOf(6, keywire.RoleGuest)
	cases := []struct {
		name string
		by   keywire.Peer
		key  keywire.Peer
		want string
	}{
		{"a full member", full, other, ""},
		{"itself", phone, phone, "forbidden"},
		{"another temporary device", phone, other, "forbidden"},
		{"a guest", guest, phone, "forbidden"},
		{"a lapsed device", full, lapsed, "not_found"},
		{"a device not temporary", full, kept, "not_temporary"},
		{"a lapsed device itself", lapsed, lapsed, "forbidden"},
	}
	for _, c := range cases {
		if got := rejected(f.doAs(c.by, "device.keep", &apppb.KeepDevice{Key: c.key.Key.String()})); got != c.want {
			t.Errorf("keep by %s: got %q, want %q", c.name, got, c.want)
		}
	}
	f.start()
	select {
	case key := <-d.kept:
		if key != other.Key.String() {
			t.Fatalf("kept %s", key)
		}
	case <-f.ctx.Done():
		t.Fatal("the accepted intent never reached the Node")
	}
	select {
	case key := <-d.kept:
		t.Fatalf("a rejected intent reached the Node: %s", key)
	default:
	}
}

// A temporary device manages no other device and lets no new one in.
func TestTemporaryDeviceManagesOnlyItself(t *testing.T) {
	f := newFixture(t)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	phone, full := peerOf(2, keywire.RoleMember), peerOf(1, keywire.RoleMember)
	d.stand(phone.Key.String(), "temporary")
	d.stand(full.Key.String(), "member")
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: full.Key.String()}, {Key: phone.Key.String()}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}}); err != nil {
		t.Fatal(err)
	}
	if err := asKeywire(f.app, phone, state.KindCommand, "node.rename", func() error { return nil }); rejected(err) != "forbidden" {
		t.Errorf("rename this Node: %v", err)
	}
	if got := rejected(f.doAs(phone, "device.revoke", &apppb.RevokeDevice{Key: full.Key.String()})); got != "forbidden" {
		t.Errorf("revoke another: %q", got)
	}
	if got := rejected(f.doAs(phone, "pairing.answer", &apppb.AnswerPairing{Id: "p1", Allow: true})); got != "forbidden" {
		t.Errorf("answer a pairing: %q", got)
	}
	if err := asKeywire(f.app, phone, state.KindCommand, inviteQuery, func() error { _, err := (inviter{f.app}).Query(f.ctx, phone, nil); return err }); rejected(err) != "forbidden" {
		t.Errorf("open an invite: %v", err)
	}
	args, _ := proto.Marshal(&apppb.OpenHandoff{Session: sid})
	if err := asKeywire(f.app, phone, state.KindCommand, handoffQuery, func() error { _, err := (handoffOpener{f.app}).Query(f.ctx, phone, args); return err }); rejected(err) != "forbidden" {
		t.Errorf("open a handoff: %v", err)
	}
	// Letting tokens cross the local network in the clear is the owner's.
	f.app.LAN = switchedLAN{&atomic.Bool{}}
	on, _ := proto.Marshal(&apppb.SetLanApi{Enabled: true})
	setLanAPI := func(peer keywire.Peer) error {
		return asKeywire(f.app, peer, state.KindCommand, lanAPIQuery, func() error { _, err := (lanAPISetter{f.app}).Query(f.ctx, peer, on); return err })
	}
	if err := setLanAPI(phone); rejected(err) != "forbidden" || f.app.LAN.LANAPI() {
		t.Errorf("turn on the plain-HTTP API: %v", err)
	}
	if err := setLanAPI(full); err != nil || !f.app.LAN.LANAPI() {
		t.Errorf("a device paired for good turns it on: %v", err)
	}
	if err := f.doAs(phone, "device.revoke", &apppb.RevokeDevice{Key: phone.Key.String()}); err != nil {
		t.Errorf("revoke itself: %v", err)
	}
}

func TestHandoffNamesAnExistingSession(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	d.links = []string{"http://node.test/#/networks/x/invites/y?open=" + sid}
	f.app.Devices = d
	full := peerOf(1, keywire.RoleMember)
	d.stand(full.Key.String(), "member")
	args, _ := proto.Marshal(&apppb.OpenHandoff{Session: sid})
	if _, err := (handoffOpener{f.app}).Query(f.ctx, full, args); rejected(err) != "not_found" {
		t.Fatalf("handoff to no session: %v", err)
	}
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir()})
	out, err := (handoffOpener{f.app}).Query(f.ctx, full, args)
	if err != nil {
		t.Fatal(err)
	}
	var h apppb.Handoff
	if err := proto.Unmarshal(out, &h); err != nil || h.GetId() != "h1" || !strings.HasSuffix(h.GetLinks()[0], sid) {
		t.Fatalf("handoff: %v %v", &h, err)
	}
}

func TestRenameDevice(t *testing.T) {
	f := newFixture(t)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	full, phone, laptop, app := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember), peerOf(3, keywire.RoleMember), peerOf(4, keywire.RoleMember)
	d.stand(full.Key.String(), "member")
	d.stand(phone.Key.String(), "temporary")
	guest := peerOf(5, keywire.RoleGuest)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: full.Key.String()}, {Key: phone.Key.String(), Temporary: true}, {Key: laptop.Key.String()}, {Key: app.Key.String(), App: true}}); err != nil {
		t.Fatal(err)
	}
	unknown := peerOf(6, keywire.RoleMember)
	cases := []struct {
		name string
		by   keywire.Peer
		key  keywire.Peer
		to   string
		want string
	}{
		{"a full member", full, laptop, "  Studio laptop ", ""},
		{"a temporary device", phone, laptop, "Mine now", "forbidden"},
		{"a temporary device itself", phone, phone, "Mine", "forbidden"},
		{"a guest", guest, laptop, "Guest's", "forbidden"},
		{"a desktop app", full, app, "Not its Node's", "forbidden"},
		{"an unknown device", full, unknown, "Nobody", "not_found"},
		{"an empty name", full, laptop, "   ", "invalid"},
		{"a long name", full, laptop, strings.Repeat("a", 65), "invalid"},
		{"a control character", full, laptop, "a\nb", "invalid"},
	}
	for _, c := range cases {
		if got := rejected(f.doAs(c.by, "device.rename", &apppb.RenameDevice{Key: c.key.Key.String(), Name: c.to})); got != c.want {
			t.Errorf("rename by %s: got %q, want %q", c.name, got, c.want)
		}
	}
	f.start()
	select {
	case got := <-d.renamed:
		if got != [2]string{laptop.Key.String(), "Studio laptop"} {
			t.Fatalf("renamed %v", got)
		}
	case <-f.ctx.Done():
		t.Fatal("the accepted intent never reached the Node")
	}
	select {
	case got := <-d.renamed:
		t.Fatalf("a rejected intent reached the Node: %v", got)
	default:
	}
}
