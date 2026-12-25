package node

import (
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func loadTestDevices(t testing.TB, dir string) (*devices, error) {
	d, _, err := loadTestDevicesID(t, dir)
	return d, err
}

// loadTestDevicesID also returns the identity, whose keypair the roster
// admits as the Node: a test that dials the Node needs it to stand the
// Node up with the key its devices recognize.
func loadTestDevicesID(t testing.TB, dir string) (*devices, identity, error) {
	t.Helper()
	id, err := loadIdentity(dir)
	if err != nil {
		return nil, identity{}, err
	}
	d, err := loadDevices(dir, id, newEndpointPublisher(dir, id, slog.Default()))
	if err != nil {
		return nil, identity{}, err
	}
	d.roster, err = keywire.OpenRoster(id.Network, &rosterFile{path: filepath.Join(dir, "roster.json")}, func() time.Time { return d.now() }, app.Domain)
	d.renewal.Roster = d.roster
	d.endpoints.id.Roster = d.roster
	d.endpoints.id.Kit.Roster = d.roster
	return d, id, err
}

func grantDevice(d *devices, key keywire.Key) error {
	err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Device", Expires: d.now().Add(30 * 24 * time.Hour)})
	if err == nil {
		d.changed()
	}
	return err
}

func isAdmitted(d *devices, key keywire.Key) bool { _, _, ok := d.roster.Admit(key); return ok }

func deviceByKey(d *devices, key keywire.Key) Device {
	for _, dev := range d.list() {
		if dev.Key == key.String() {
			return dev
		}
	}
	return Device{}
}

type failedRosterStore struct{ keywire.RosterStore }

func (failedRosterStore) Save([][]byte) error { return errors.New("roster save failed") }

func failRosterWrites(t testing.TB, d *devices) func() {
	t.Helper()
	before := d.roster
	store := keywire.MemoryRosterStore()
	if err := store.Save(before.Records()); err != nil {
		t.Fatal(err)
	}
	var err error
	d.roster, err = keywire.OpenRoster(keywire.GenesisNetwork(d.signer.Public(), app.Domain), failedRosterStore{store}, func() time.Time { return d.now() }, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	d.renewal.Roster = d.roster
	d.endpoints.id.Roster = d.roster
	d.endpoints.id.Kit.Roster = d.roster
	return func() {
		d.roster = before
		d.renewal.Roster = before
		d.endpoints.id.Roster = before
		d.endpoints.id.Kit.Roster = before
	}
}
