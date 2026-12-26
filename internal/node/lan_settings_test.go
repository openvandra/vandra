package node

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestLANSettingsRestart(t *testing.T) {
	dir := t.TempDir()
	m, _ := testLANManager(t, dir, nil)
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(dir, "lan.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !privateMode(stat.Mode()) {
		t.Fatalf("settings mode: %o", stat.Mode().Perm())
	}
	m.Close()
	restarted, _ := testLANManager(t, dir, nil)
	if err := restarted.start(false); err != nil {
		t.Fatal(err)
	}
	if info := restarted.Info(); !info.Enabled || info.Fixed || info.Error != "" || len(info.URLs) != 1 {
		t.Fatalf("restart: %+v", info)
	}
	for _, s := range lanServers(restarted) {
		requestLAN(t, s)
	}
	if _, err := restarted.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	restarted.Close()
	off, _ := testLANManager(t, dir, nil)
	if err := off.start(false); err != nil || off.Info().Enabled || len(lanServers(off)) != 0 {
		t.Fatalf("off did not survive restart: %+v, %v", off.Info(), err)
	}
}

func TestLANServedUntilTurnedOff(t *testing.T) {
	dir := t.TempDir()
	m, _ := testLANManager(t, dir, nil)
	m.byDefault = true
	if err := m.start(false); err != nil {
		t.Fatal(err)
	}
	if info := m.Info(); !info.Enabled || len(info.URLs) == 0 {
		t.Fatalf("a new Node does not serve its network: %+v", info)
	}
	if _, err := m.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	m.Close()
	off, _ := testLANManager(t, dir, nil)
	off.byDefault = true
	if err := off.start(false); err != nil || off.Info().Enabled {
		t.Fatalf("turned off, served again: %+v, %v", off.Info(), err)
	}
}

func TestLANSettingsRejectBrokenFiles(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"oversized", strings.Repeat(" ", maxLANFile+1), "too large"},
		{"garbled", "{broken", "malformed"},
		{"trailing JSON", "{} {}", "malformed"},
		{"wrong type", `{"enabled":"yes"}`, "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "lan.json"), []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadLAN(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error: %v", err)
			}
			p := &lanPublications{}
			m, _ := testLANManager(t, dir, p.publish)
			if err := m.start(false); err != nil {
				t.Fatalf("saved setting stopped startup: %v", err)
			}
			if info, count := p.snapshot(); !strings.Contains(info.Error, tc.want) || len(info.URLs) != 0 || count != 1 {
				t.Fatalf("broken file publication: %+v (%d)", info, count)
			}
		})
	}
}

func TestLANSettingsPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "lan.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	m, _ := testLANManager(t, dir, nil)
	info, err := m.SetLAN(true)
	if err == nil || !strings.Contains(info.Error, "persist LAN") || !info.Enabled || len(info.URLs) != 1 {
		t.Fatalf("persistence failure lost live setting: %+v, %v", info, err)
	}
	for _, s := range lanServers(m) {
		requestLAN(t, s)
	}
}

func TestLANManagerFixed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lan.json")
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ := testLANManager(t, dir, nil)
	if err := m.start(true); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		info, err := m.SetLAN(enabled)
		if !errors.Is(err, app.ErrLANFixed) || !info.Fixed || !info.Enabled || len(info.URLs) != 1 {
			t.Fatalf("fixed: %+v, %v", info, err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "broken" {
		t.Fatalf("fixed overwrote settings: %q, %v", b, err)
	}
}

func TestLANStartupBindFailure(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved", true: "flag"}[fixed], func(t *testing.T) {
			dir := t.TempDir()
			if !fixed {
				if err := saveLAN(dir, true); err != nil {
					t.Fatal(err)
				}
			}
			p := &lanPublications{}
			m, n := testLANManager(t, dir, p.publish)
			n.fail = true
			if err := m.start(fixed); (err != nil) != fixed {
				t.Fatalf("startup failure: %v (fixed %v)", err, fixed)
			}
			if info, count := p.snapshot(); info.Error == "" || len(info.URLs) != 0 || info.Fixed != fixed || !info.Enabled || count != 1 {
				t.Fatalf("startup publication: %+v (%d)", info, count)
			}
			if fixed {
				if _, err := os.Stat(filepath.Join(dir, "lan.json")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("flags persisted settings: %v", err)
				}
			}
		})
	}
}

// The API's plain-HTTP setting is kept across restarts beside serving the
// network, neither changing the other: set first, it keeps the network
// served as it is by default. Given at startup, it cannot be changed.
func TestLANAPISettingKeptApartFromServing(t *testing.T) {
	dir := t.TempDir()
	m, _ := testLANManager(t, dir, nil)
	m.byDefault = true
	if err := m.start(false); err != nil {
		t.Fatal(err)
	}
	if info, err := m.SetLANAPI(true); err != nil || !info.API || !m.LANAPI() {
		t.Fatalf("on: %+v, %v", info, err)
	}
	if _, err := m.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	m.Close()
	restarted, _ := testLANManager(t, dir, nil)
	if err := restarted.start(false); err != nil {
		t.Fatal(err)
	}
	if info := restarted.Info(); info.Enabled || !info.API || !restarted.LANAPI() {
		t.Fatalf("restarted: %+v", info)
	}
	restarted.Close()
	fixed, _ := testLANManager(t, dir, nil)
	fixed.apiFixed = true
	if err := fixed.start(false); err != nil {
		t.Fatal(err)
	}
	if _, err := fixed.SetLANAPI(false); !errors.Is(err, app.ErrLANAPIFixed) || !fixed.LANAPI() {
		t.Fatalf("a fixed setting changed: %v", err)
	}
}

// A Node's Exit started offline serves once an address appears; an
// address it cannot bind still fails it, as with an explicit --lan.
func TestNodeExitWaitsOfflineForALANAddress(t *testing.T) {
	m, n := testLANManager(t, t.TempDir(), nil)
	m.waitForAddress = true
	n.set("127.0.0.1")
	if err := m.start(true); err != nil {
		t.Fatal(err)
	}
	n.set("fd00::1")
	m.rescan()
	if info := m.Info(); len(info.URLs) != 1 || info.Error != "" {
		t.Fatalf("LAN did not follow the new address: %+v", info)
	}

	// The only address goes while it is being bound, as when a link
	// drops just as the Exit starts: still offline, not a failure.
	gone, n := testLANManager(t, t.TempDir(), nil)
	gone.waitForAddress = true
	n.set("fd00::1")
	listen := gone.listen
	gone.listen = func(network, addr string) (net.Listener, error) {
		n.set()
		return nil, errors.New("synthetic: address not available")
	}
	if err := gone.start(true); err != nil {
		t.Fatalf("an address gone while binding failed the start: %v", err)
	}
	gone.listen = listen
	n.set("fd00::1")
	gone.rescan()
	if info := gone.Info(); len(info.URLs) != 1 || info.Error != "" {
		t.Fatalf("LAN did not take the address back: %+v", info)
	}

	bound, n := testLANManager(t, t.TempDir(), nil)
	bound.waitForAddress = true
	n.fail = true
	if err := bound.start(true); err == nil {
		t.Fatal("a LAN address that cannot be bound was accepted")
	}
}
