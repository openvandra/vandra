package app

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type answered struct {
	id    string
	allow bool
}

// fakeDevices reports calls through channels; its configuration is set
// before commands are sent.
type fakeDevices struct {
	// standings holds "temporary" or "member" by key; the App reads it
	// from its own goroutines, so it is read and written under mu.
	mu        sync.Mutex
	standings map[string]string
	kept      chan string
	renamed   chan [2]string
	revoked   chan string
	answers   chan answered
	revoke    func(string) (bool, error)
	answer    func(string, bool) bool
	links     []string
	expires   time.Time
	err       error
}

func newFakeDevices() *fakeDevices {
	return &fakeDevices{revoked: make(chan string, maxDevices), answers: make(chan answered, maxPairings), kept: make(chan string, maxDevices), renamed: make(chan [2]string, maxDevices), standings: map[string]string{}}
}

func (d *fakeDevices) Revoke(key string) (bool, error) {
	d.revoked <- key
	if d.revoke != nil {
		return d.revoke(key)
	}
	return true, nil
}

func (d *fakeDevices) AnswerPairing(id string, allow bool) bool {
	d.answers <- answered{id, allow}
	if d.answer != nil {
		return d.answer(id, allow)
	}
	return true
}

func (d *fakeDevices) Invite() ([]string, string, time.Time, error) {
	return d.links, "", d.expires, d.err
}

func (d *fakeDevices) Handoff(string) (string, []string, time.Time, error) {
	return "h1", d.links, d.expires, d.err
}

// Standing reads standings: absent keys are no members.
func (d *fakeDevices) Standing(key string) (bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.standings[key]
	return ok, s == "temporary"
}

// stand gives the device with key standing, "member" or "temporary", or
// none when standing is "".
func (d *fakeDevices) stand(key, standing string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if standing == "" {
		delete(d.standings, key)
		return
	}
	d.standings[key] = standing
}

// leaveAll takes every device's standing away.
func (d *fakeDevices) leaveAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.standings)
}

func (d *fakeDevices) Keep(key string) (bool, error) {
	d.kept <- key
	return true, nil
}

func (d *fakeDevices) Rename(key, name string) (bool, error) {
	d.renamed <- [2]string{key, name}
	return true, nil
}

func TestSetDevicesReplacesCollection(t *testing.T) {
	f := newFixture(t)
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: a}, {Key: b}}); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(devicesName)) != 2 {
		t.Fatal("initial devices missing")
	}
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: b, PairedMs: 1000, LastSeenMs: 2000, App: true, Online: true}, {Key: c}}); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(devicesName)
	var got apppb.Device
	if err := proto.Unmarshal(rows[b], &got); err != nil {
		t.Fatal(err)
	}
	want := &apppb.Device{Key: b, PairedMs: 1000, LastSeenMs: 2000, App: true, Online: true}
	if len(rows) != 2 || rows[a] != nil || rows[c] == nil || !proto.Equal(&got, want) {
		t.Fatalf("devices = %v, updated row = %v", rows, &got)
	}
	if err := f.app.SetDevices(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(devicesName)) != 0 {
		t.Fatal("devices not cleared")
	}
}

func TestSetPairingsReplacesCollection(t *testing.T) {
	f := newFixture(t)
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}, {ID: "p2"}}); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(pairings)) != 2 {
		t.Fatal("initial pairings missing")
	}
	key := strings.Repeat("a", 64)
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p2", Key: key, Code: "123456", StartedMs: 1000, ExpiresMs: 2000}}); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(pairings)
	var got apppb.Pairing
	if err := proto.Unmarshal(rows["p2"], &got); err != nil {
		t.Fatal(err)
	}
	want := &apppb.Pairing{Id: "p2", Key: key, Code: "123456", StartedMs: 1000, ExpiresMs: 2000}
	if len(rows) != 1 || rows["p1"] != nil || !proto.Equal(&got, want) {
		t.Fatalf("pairings = %v, updated row = %v", rows, &got)
	}
	if err := f.app.SetPairings(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(pairings)) != 0 {
		t.Fatal("pairings not cleared")
	}
}

func TestDeviceListBoundsLeaveCollectionsUnchanged(t *testing.T) {
	f := newFixture(t)
	devices := make([]DeviceInfo, maxDevices)
	for i := range devices {
		devices[i].Key = fmt.Sprintf("%064x", i)
	}
	if err := f.app.SetDevices(f.ctx, devices); err != nil {
		t.Fatal(err)
	}
	before := f.rows(devicesName)
	if len(before) != maxDevices {
		t.Fatalf("got %d devices", len(before))
	}
	var rejection *state.Rejection
	err := f.app.SetDevices(f.ctx, append(devices, DeviceInfo{Key: strings.Repeat("f", 64)}))
	if err == nil || errors.As(err, &rejection) || !reflect.DeepEqual(f.rows(devicesName), before) {
		t.Fatalf("oversized devices: %v", err)
	}
	waiting := make([]PairingInfo, maxPairings)
	for i := range waiting {
		waiting[i].ID = fmt.Sprintf("p%d", i)
	}
	if err := f.app.SetPairings(f.ctx, waiting); err != nil {
		t.Fatal(err)
	}
	before = f.rows(pairings)
	if len(before) != maxPairings {
		t.Fatalf("got %d pairings", len(before))
	}
	err = f.app.SetPairings(f.ctx, append(waiting, PairingInfo{ID: "extra"}))
	if err == nil || errors.As(err, &rejection) || !reflect.DeepEqual(f.rows(pairings), before) {
		t.Fatalf("oversized pairings: %v", err)
	}
}

func TestRevokeDevice(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	f.app.Devices = d
	key := strings.Repeat("a", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		f.reject("invalid", "device.revoke", &apppb.RevokeDevice{Key: key})
	}
	f.reject("not_found", "device.revoke", &apppb.RevokeDevice{Key: strings.Repeat("b", 64)})
	f.must("device.revoke", &apppb.RevokeDevice{Key: key})
	select {
	case got := <-d.revoked:
		if got != key {
			t.Fatalf("revoked %q, want %q", got, key)
		}
	case <-f.ctx.Done():
		t.Fatal("revoke never reached the Node")
	}
	f.stop()
	if len(d.revoked) != 0 || len(f.rows(devicesName)) != 1 {
		t.Fatal("rejected command reached the Node or mirror changed without publication")
	}
}

func TestAnswerPairing(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	f.app.Devices = d
	id := strings.Repeat("p", 64)
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: id}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", strings.Repeat("p", 65), strings.Repeat("é", 33)} {
		f.reject("invalid", "pairing.answer", &apppb.AnswerPairing{Id: id})
	}
	f.reject("not_found", "pairing.answer", &apppb.AnswerPairing{Id: "gone"})
	for _, want := range []answered{{id: id, allow: true}, {id: id}} {
		f.must("pairing.answer", &apppb.AnswerPairing{Id: want.id, Allow: want.allow})
		select {
		case got := <-d.answers:
			if got != want {
				t.Fatalf("answer = %v", got)
			}
		case <-f.ctx.Done():
			t.Fatal("answer never reached the Node")
		}
	}
	f.stop()
	if len(d.answers) != 0 || len(f.rows(pairings)) != 1 {
		t.Fatal("rejected command reached the Node or mirror changed without publication")
	}
}

func TestDeviceCommandsNeedDevices(t *testing.T) {
	f := newFixture(t)
	f.reject("unavailable", "device.revoke", &apppb.RevokeDevice{Key: strings.Repeat("a", 64)})
	f.reject("unavailable", "pairing.answer", &apppb.AnswerPairing{Id: "p1"})
}

func TestDeviceCommandsRejectMalformedPayloads(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"device.revoke", "pairing.answer"} {
		var rejection *state.Rejection
		err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.commands()[name](f.ctx, state.Call{Tx: tx, Payload: []byte{0xff}})
		})
		if !errors.As(err, &rejection) || rejection.Code != "invalid" {
			t.Fatalf("%s malformed payload: %v", name, err)
		}
	}
}

func TestDeviceIntentsCoalesce(t *testing.T) {
	f := newFixture(t)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	key := strings.Repeat("a", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}}); err != nil {
		t.Fatal(err)
	}
	for _, allow := range []bool{true, false} {
		f.must("device.revoke", &apppb.RevokeDevice{Key: key})
		f.must("pairing.answer", &apppb.AnswerPairing{Id: "p1", Allow: allow})
	}
	f.start()
	select {
	case got := <-d.answers:
		if got != (answered{id: "p1"}) {
			t.Fatalf("last answer = %v", got)
		}
	case <-f.ctx.Done():
		t.Fatal("pending intents never reached the Node")
	}
	f.stop()
	if len(d.revoked) != 1 || len(d.answers) != 0 {
		t.Fatal("pending intents were not coalesced")
	}
}

func TestDevicePublicationDropsStaleIntents(t *testing.T) {
	f := newFixture(t)
	f.stop()
	f.app.Devices = newFakeDevices()
	for i := range maxDevices + 1 {
		key, id := fmt.Sprintf("%064x", i), fmt.Sprintf("p%d", i)
		if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key}}); err != nil {
			t.Fatal(err)
		}
		if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: id}}); err != nil {
			t.Fatal(err)
		}
		f.must("device.revoke", &apppb.RevokeDevice{Key: key})
		f.must("pairing.answer", &apppb.AnswerPairing{Id: id, Allow: true})
		if len(f.app.pendingRevokes) != 1 || len(f.app.pendingAnswers) != 1 {
			t.Fatal("pending intents outlived their mirrored targets")
		}
	}
}

func TestDeviceNodeFailuresLeaveMirrorsUnchanged(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	d.revoke = func(string) (bool, error) { return false, errors.New("revoke failed") }
	d.answer = func(string, bool) bool { return false }
	f.app.Devices = d
	key := strings.Repeat("a", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}}); err != nil {
		t.Fatal(err)
	}
	f.must("device.revoke", &apppb.RevokeDevice{Key: key})
	f.must("pairing.answer", &apppb.AnswerPairing{Id: "p1", Allow: true})
	select {
	case <-d.answers:
	case <-f.ctx.Done():
		t.Fatal("failed Node calls stopped the loop")
	}
	f.stop()
	if len(d.revoked) != 1 || len(f.rows(devicesName)) != 1 || len(f.rows(pairings)) != 1 {
		t.Fatal("Node failure changed the mirrored collections")
	}
}

func TestDeviceCommandsCanRepublishSynchronously(t *testing.T) {
	f := newFixture(t)
	key, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key}, {Key: other}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}, {ID: "p2"}}); err != nil {
		t.Fatal(err)
	}
	d := newFakeDevices()
	d.revoke = func(string) (bool, error) {
		err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: other}})
		return err == nil, err
	}
	d.answer = func(string, bool) bool {
		return f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p2"}}) == nil
	}
	f.app.Devices = d
	done := make(chan error, 1)
	go func() {
		if err := f.do("device.revoke", &apppb.RevokeDevice{Key: key}); err != nil {
			done <- err
			return
		}
		done <- f.do("pairing.answer", &apppb.AnswerPairing{Id: "p1", Allow: true})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-f.ctx.Done():
		t.Fatal("device commands deadlocked")
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		devices, waiting := f.rows(devicesName), f.rows(pairings)
		if len(devices) == 1 && devices[other] != nil && len(waiting) == 1 && waiting["p2"] != nil {
			break
		}
		select {
		case <-f.ctx.Done():
			t.Fatal("Node callbacks did not replace the collections")
		case <-tick.C:
		}
	}
}

func TestInvite(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	d.links = []string{"https://node.example.invalid/pair#invite", "https://other.example.invalid/pair#invite"}
	d.expires = time.UnixMilli(123456789)
	f.app.Devices = d
	args, err := proto.Marshal(&apppb.OpenInvite{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := (inviter{f.app}).Query(f.ctx, keywire.Peer{}, args)
	if err != nil {
		t.Fatal(err)
	}
	var got apppb.Invite
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&got, &apppb.Invite{Links: d.links, ExpiresMs: d.expires.UnixMilli()}) {
		t.Fatalf("invite = %v", &got)
	}
	d.err = errors.New("invite failed")
	if _, err := (inviter{f.app}).Query(f.ctx, keywire.Peer{}, args); !errors.Is(err, d.err) {
		t.Fatalf("invite error = %v", err)
	}
}

func TestInviteRejectsUnavailableAndMalformed(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		args []byte
		code string
	}{{nil, "unavailable"}, {[]byte{0xff}, "invalid"}} {
		var rejection *state.Rejection
		if _, err := (inviter{f.app}).Query(f.ctx, keywire.Peer{}, tc.args); !errors.As(err, &rejection) || rejection.Code != tc.code {
			t.Fatalf("invite query %x: got %v, want %s", tc.args, err, tc.code)
		}
	}
}

func TestLocalCallRequiresCurrentPermanentMembership(t *testing.T) {
	devices := newFakeDevices()
	a := &App{Devices: devices}
	key := peerOf(1, keywire.RoleMember).Key
	for _, standing := range []string{"temporary", ""} {
		devices.stand(key.String(), standing)
		for _, name := range []string{"tokens", "token.create"} {
			if _, err := a.CallAsDevice(t.Context(), key, name, nil); err == nil || !strings.HasPrefix(err.Error(), "forbidden:") {
				t.Fatalf("standing %q called %s: %v", standing, name, err)
			}
		}
	}
}
