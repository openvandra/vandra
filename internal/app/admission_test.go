package app

import (
	"context"
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"strings"
	"testing"
	"time"
)

type fakeAdmission struct {
	calls   int
	entered chan struct{}
	release <-chan struct{}
}

func (f *fakeAdmission) AdmissionInfos() []AdmissionInfo { return nil }

func (f *fakeAdmission) ConfigureAdmission(ctx context.Context, id string, on bool, values []byte, _ map[string]string) (AdmissionInfo, error) {
	f.calls++
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return AdmissionInfo{}, ctx.Err()
		}
	}
	return AdmissionInfo{ID: id, Name: "Synthetic", Enabled: on, Values: values, Secrets: map[string]bool{"/secret": true}}, nil
}
func TestAdmissionAndPasswordRequirePermanentNetworkDevice(t *testing.T) {
	f := newFixture(t)
	d := newFakeDevices()
	f.app.Devices = d
	permanent := peerOf(1, keywire.RoleMember)
	temporary := peerOf(2, keywire.RoleMember)
	d.standings[permanent.Key.String()] = "member"
	d.standings[temporary.Key.String()] = "temporary"
	backend := &fakeAdmission{}
	f.app.Admission = backend
	passwordCalls := 0
	f.app.Password = fakePassword{func(string) (bool, error) { passwordCalls++; return true, nil }}
	q, _ := proto.Marshal(&apppb.ConfigureAdmission{Id: "example", Enabled: true, ValuesJson: []byte(`{}`), Secrets: map[string]string{"/secret": "synthetic-private-value"}})
	for _, peer := range []keywire.Peer{peerOf(3, keywire.RoleGuest), temporary, peerOf(4, keywire.RoleMember), peerOf(5, keywire.RoleOwner)} {
		if _, err := (admissionSetter{f.app}).Query(f.ctx, peer, q); rejected(err) != "forbidden" {
			t.Fatalf("admission accepted %v: %v", peer.Role, err)
		}
		if _, err := (passwordSetter{f.app}).Query(f.ctx, peer, nil); rejected(err) != "forbidden" {
			t.Fatalf("password accepted %v: %v", peer.Role, err)
		}
	}
	if backend.calls != 0 || passwordCalls != 0 {
		t.Fatal("unauthorized request reached backend")
	}
	reply, err := (admissionSetter{f.app}).Query(f.ctx, permanent, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{reply, f.rows(admissionName)["example"]} {
		if strings.Contains(string(b), "synthetic-private-value") {
			t.Fatal("secret published")
		}
	}
	if backend.calls != 1 {
		t.Fatal("permanent member refused")
	}
}

func TestAdmissionMutationRefusesConcurrentSettingsWithoutQueuing(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	defer close(release)
	backend := &fakeAdmission{entered: make(chan struct{}, 1), release: release}
	f.app.Admission = backend
	args, _ := proto.Marshal(&apppb.ConfigureAdmission{Id: "example", ValuesJson: []byte(`{}`)})
	peer := peerOf(1, keywire.RoleMember)
	first := make(chan error, 1)
	go func() { _, err := (admissionSetter{f.app}).Query(f.ctx, peer, args); first <- err }()
	select {
	case <-backend.entered:
	case <-time.After(time.Second):
		t.Fatal("configure did not start")
	}
	concurrent := make(chan error, 1)
	go func() { _, err := (passwordSetter{f.app}).Query(f.ctx, peer, nil); concurrent <- err }()
	select {
	case err := <-concurrent:
		if rejected(err) != "busy" {
			t.Fatalf("concurrent password mutation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("settings mutation queued")
	}
}

func TestAdmissionViewRejectsTemporaryReaders(t *testing.T) {
	f := newFixture(t)
	devices := newFakeDevices()
	f.app.Devices = devices
	permanent, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.standings[permanent.Key.String()] = "member"
	devices.standings[temporary.Key.String()] = "temporary"
	if err := f.app.SetAdmissionInfo(f.ctx, AdmissionInfo{ID: "example", Enabled: true, Values: []byte(`{"subjects":"synthetic-member"}`), Secrets: map[string]bool{"/secret": true}}); err != nil {
		t.Fatal(err)
	}
	var view state.RowView
	for _, collection := range f.app.Collections() {
		if collection.Name == admissionName {
			view = collection.View
		}
	}
	if view == nil {
		t.Fatal("admission subscriptions bypass the permanent-device view")
	}
	if _, err := view.ViewRows(f.ctx, temporary, admissionName, 0, 16, 8192); rejected(err) != "forbidden" {
		t.Fatalf("temporary reader: %v", err)
	}
	if page, err := view.ViewRows(f.ctx, permanent, admissionName, 0, 16, 8192); err != nil || len(page.Rows) != 1 {
		t.Fatalf("permanent reader: %+v %v", page, err)
	}
	// Standing is checked on subsequent subscription batches as well.
	devices.standings[permanent.Key.String()] = "temporary"
	if _, err := view.ViewRows(f.ctx, permanent, admissionName, 0, 16, 8192); rejected(err) != "forbidden" {
		t.Fatalf("demoted subscriber: %v", err)
	}
}
