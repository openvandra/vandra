package node

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestRelaysSettingsLiveAndRestart(t *testing.T) {
	dir := t.TempDir()
	m, err := newRelaysManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var published []string
	m.changed = func(urls []string) { published = urls }
	m.states = func() []keywire.RelayState {
		return []keywire.RelayState{{URL: "wss://relay.example/", Connected: true}}
	}
	urls := []string{"wss://relay.example/", "ws://backup.example/ws"}
	worker := app.CloudflareSource{Account: strings.Repeat("0a", 16), Script: "vandra-relay", Networks: []string{strings.Repeat("cd", 32)}}
	info, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 7, Cloudflare: map[string]app.CloudflareSource{urls[0]: worker, "wss://gone.example/": worker}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(published, urls) || !reflect.DeepEqual(info.URLs, urls) || len(info.States) != 1 || !info.States[0].Connected {
		t.Fatalf("live setting: %+v", info)
	}
	urls[0] = "ws://changed.example/"
	if m.URLs()[0] == urls[0] {
		t.Fatal("manager retained caller's slice")
	}
	saved, err := os.Stat(filepath.Join(dir, "relays.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !privateMode(saved.Mode()) {
		t.Fatal("settings permissions")
	}
	restarted, err := newRelaysManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if held, _ := restarted.SharedRelays(); !reflect.DeepEqual(held.URLs, m.URLs()) || held.ChangedMs != 7 || len(held.Cloudflare) != 1 || !reflect.DeepEqual(held.Cloudflare["wss://relay.example/"], worker) {
		t.Fatalf("settings not retained: %+v", held)
	}
	if _, err := m.SetRelays(app.SharedRelays{ChangedMs: 8}); err != nil {
		t.Fatal(err)
	}
	// A list kept before the Network shared one is its first, changed at 0.
	if err := os.WriteFile(filepath.Join(dir, "relays.json"), []byte(`{"urls":["wss://relay.example/"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if kept, err := newRelaysManager(dir, nil); err != nil {
		t.Fatal(err)
	} else if held, _ := kept.SharedRelays(); len(held.URLs) != 1 || held.ChangedMs != 0 {
		t.Fatalf("kept list: %+v", held)
	}
	if _, err := m.SetRelays(app.SharedRelays{ChangedMs: 9}); err != nil {
		t.Fatal(err)
	}
	empty, err := newRelaysManager(dir, nil)
	if err != nil || len(empty.URLs()) != 0 {
		t.Fatal("clear not retained", err)
	}
}

func TestRelaysFixedAndPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	urls := []string{"wss://fixed.example/"}
	m, err := newRelaysManager(dir, &urls)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := m.SetRelays(app.SharedRelays{ChangedMs: 8}); !errors.Is(err, app.ErrRelaysFixed) || !info.Fixed {
		t.Fatal("fixed setting changed", err)
	}
	if _, err := m.SharedRelays(); !errors.Is(err, app.ErrRelaysFixed) {
		t.Fatal("fixed relays offered as the Network's", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "relays.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fixed setting wrote file")
	}
	m, err = newRelaysManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "relays.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 7}); err == nil || len(m.URLs()) != 0 {
		t.Fatal("failed write changed active setting")
	}
}

func TestRelaysValidation(t *testing.T) {
	for _, urls := range [][]string{
		{"https://relay.example/"}, {"ws://"}, {"ws://a b"}, {"ws://é"},
		{"wss://" + strings.Repeat("a", 115)}, {"ws://relay.example/", "ws://relay.example/"},
		{"ws://user:password@relay.example/"}, {"ws://relay.example/#fragment"},
	} {
		if _, err := ValidateRelays(urls); err == nil {
			t.Fatalf("accepted %q", urls)
		}
	}
	for _, data := range []string{strings.Repeat(" ", maxRelaysFile+1), "{", `{"urls":["https://relay.example/"]}`, `{"urls":[],"changed_ms":-1}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "relays.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newRelaysManager(dir, nil); err == nil {
			t.Fatal("accepted broken settings")
		}
		urls := []string{"ws://fixed.example/"}
		if _, err := newRelaysManager(dir, &urls); err != nil {
			t.Fatal("flags did not override file", err)
		}
	}
}

func TestRelaysPublishedAndReplaced(t *testing.T) {
	p := testEndpointPublisher(t)
	m, err := newRelaysManager(p.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.changed = p.setRelays
	for _, urls := range [][]string{{"wss://first.example/"}, {"ws://second.example/", "wss://third.example/"}, nil} {
		if _, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 7}); err != nil {
			t.Fatal(err)
		}
		if err := p.flush(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.id.Roster.Owners()[0].Relays, urls) {
			t.Fatal("signed record did not follow setting")
		}
		records := p.id.Roster.Records()
		if err := p.flush(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(p.id.Roster.Records(), records) {
			t.Fatal("unchanged relay setting signed again")
		}
	}
}

func TestManyRelaysPersistWithReadableBootstrapFile(t *testing.T) {
	dir := t.TempDir()
	urls := []string{"wss://first.example/", "wss://second.example/", "wss://third.example/", "wss://fourth.example/", "wss://fifth.example/"}
	m, err := newRelaysManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 7}); err != nil {
		t.Fatal(err)
	}
	restarted, err := newRelaysManager(dir, nil)
	if err != nil || !slices.Equal(restarted.URLs(), urls) {
		t.Fatalf("restart: %v", err)
	}
	legacy, err := readRelays(filepath.Join(dir, "relays.json"))
	if err != nil || !slices.Equal(legacy.URLs, urls[:2]) {
		t.Fatalf("bootstrap: %+v, %v", legacy, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "relays.json"), []byte(`{"urls":["wss://changed.example/"],"changed_ms":8}`), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := newRelaysManager(dir, nil)
	if err != nil || !slices.Equal(changed.URLs(), []string{"wss://changed.example/"}) {
		t.Fatalf("downgrade change: %v", err)
	}
	tooMany := make([]string, keywire.MaxRelays+1)
	if _, err := ValidateRelays(tooMany); err == nil {
		t.Fatal("unbounded relay list")
	}
}

func TestRelaysValidationAcceptsTransportBound(t *testing.T) {
	urls := make([]string, keywire.MaxRelays)
	for i := range urls {
		urls[i] = fmt.Sprintf("wss://relay-%d.example/", i)
	}
	if got, err := ValidateRelays(urls); err != nil || !slices.Equal(got, urls) {
		t.Fatalf("transport bound: %v", err)
	}
}

func TestExistingRelayListKeepsEveryURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "relays.json")
	data := []byte(`{"urls":["wss://first.example/","wss://second.example/","wss://third.example/"],"changed_ms":7,"cloudflare":{"wss://third.example/":{"account":"synthetic","script":"relay"}}}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	shared, err := loadRelays(dir)
	if err != nil || len(shared.URLs) != 3 || len(shared.Cloudflare) != 1 {
		t.Fatalf("existing list: %+v, %v", shared, err)
	}
	kept, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(kept, data) {
		t.Fatalf("loading rewrote the list: %s, %v", kept, err)
	}
}

// A newer revision of the same addresses, as a Node receives after an
// outage, is kept without redialing or telling the Exit; a new order is
// a change.
func TestRelayRevisionOfTheSameAddressesChangesNothing(t *testing.T) {
	m, err := newRelaysManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	urls := []string{"wss://relay.example/", "wss://backup.example/"}
	if _, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 1}); err != nil {
		t.Fatal(err)
	}
	var changes [][]string
	m.changed = func(urls []string) { changes = append(changes, urls) }
	worker := app.CloudflareSource{Account: strings.Repeat("0a", 16), Script: "relay"}
	if _, err := m.SetRelays(app.SharedRelays{URLs: urls, ChangedMs: 2, Cloudflare: map[string]app.CloudflareSource{urls[0]: worker}}); err != nil {
		t.Fatal(err)
	}
	if held, err := m.SharedRelays(); err != nil || held.ChangedMs != 2 || len(held.Cloudflare) != 1 {
		t.Fatalf("revision not kept: %+v, %v", held, err)
	}
	if len(changes) != 0 {
		t.Fatalf("same addresses published: %v", changes)
	}
	if _, err := m.SetRelays(app.SharedRelays{URLs: []string{urls[1], urls[0]}, ChangedMs: 3}); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0][0] != urls[1] {
		t.Fatalf("new order not published: %v", changes)
	}
}
