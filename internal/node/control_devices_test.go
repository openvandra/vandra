package node

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func deviceList(t *testing.T, dir string) []Device {
	t.Helper()
	answer, err := Ask(dir, "devices")
	if err != nil {
		t.Fatal(err)
	}
	var list []Device
	if err := json.Unmarshal([]byte(answer), &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestDevicesListAndRevoke(t *testing.T) {
	dir := shortDir(t)
	keys := []keywire.Key{{0xab, 0xcd, 1}, {0xab, 0xcd, 2}, {0xef, 1}}
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if err := grantDevice(d, key); err != nil {
			t.Fatal(err)
		}
	}
	published := &publications{}
	startWith(t, dir, Config{hooks: published.hooks()})
	got := deviceList(t, dir)
	if len(got) != 3 || got[0].Key != keys[0].String() || got[1].Key != keys[1].String() || got[2].Key != keys[2].String() {
		t.Fatalf("list not sorted by pairing time then key: %+v", got)
	}
	initial := published.paired()
	if len(initial) != 3 || initial[0].Key != keys[0].String() || initial[0].Online {
		t.Fatalf("initial devices not published: %+v", initial)
	}
	for _, tc := range []struct{ prefix, problem string }{
		{"abcd", "prefix abcd matches 2 devices"},
		{"ffff", "no device matches ffff"},
		{"abc", "4 to 64"},
		{"abcdg", "only hex"},
		{"abcd 1", "only hex"},
		{strings.Repeat("a", 65), "4 to 64"},
	} {
		if _, err := Ask(dir, "revoke "+tc.prefix); err == nil || !strings.Contains(err.Error(), tc.problem) {
			t.Errorf("revoke %q: %v", tc.prefix, err)
		}
	}
	if len(deviceList(t, dir)) != 3 {
		t.Fatal("invalid revocation changed devices")
	}
	if answer, err := Ask(dir, "revoke ABCD01"); err != nil || answer != "revoked abcd01"+strings.Repeat("0", 6) {
		t.Fatalf("revoke: %q, %v", answer, err)
	}
	got = deviceList(t, dir)
	if len(got) != 2 || got[0].Key != keys[1].String() {
		t.Fatalf("after revoke: %+v", got)
	}
	eventually(t, func() bool { list := published.paired(); return len(list) == 2 && list[0].Key == keys[1].String() })
	stored, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if isAdmitted(stored, keys[0]) || len(stored.list()) != 2 {
		t.Fatal("revocation was not persisted")
	}
}

func TestRevokeClosesLiveConnectionsAndRejectsKey(t *testing.T) {
	dir := shortDir(t)
	published := &publications{}
	n := startWith(t, dir, Config{hooks: published.hooks()})
	kp, _ := keywire.GenerateKeypair()
	c := client(t, n.network, kp)
	conn, err := pairAllowed(t, n, c, n.secret)
	if err != nil {
		t.Fatal(err)
	}
	var got []Device
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		got = deviceList(t, dir)
		if len(got) == 1 && got[0].LastSeenMs != 0 {
			break
		}
	}
	if len(got) != 1 || got[0].Key != kp.Public.String() || got[0].LastSeenMs == 0 {
		t.Fatalf("connected device: %+v", got)
	}
	select {
	case <-conn.Done():
		t.Fatal("connection closed before revocation")
	default:
	}
	if _, err := Ask(dir, "revoke "+kp.Public.String()[:12]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("revoked device still has an open connection")
	}
	if err := c.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("revoked device admitted")
	}
	if got := deviceList(t, dir); len(got) != 0 {
		t.Fatalf("revoked device listed: %+v", got)
	}
	eventually(t, func() bool { return len(published.paired()) == 0 })
	n.stop()
	n = start(t, dir)
	if err := c.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("revoked device admitted after restart")
	}
}

func TestControlListsMaximumDevices(t *testing.T) {
	dir := shortDir(t)
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxDevices {
		if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: keywire.Key{byte(i), 1}, Name: strings.Repeat("<", 64), Expires: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	list := d.list()
	start(t, dir)
	if got := deviceList(t, dir); len(got) != maxDevices || got[maxDevices-1].Key != list[maxDevices-1].Key {
		t.Fatalf("full device list was truncated: %d devices", len(got))
	}
	if _, err := Ask(dir, "revoke "+list[0].Key); err != nil {
		t.Fatalf("full key request did not fit: %v", err)
	}
}

func TestControlRejectsOversizedOrIncompleteMessages(t *testing.T) {
	for _, request := range []string{strings.Repeat("a", maxControlLine), "devices\nrevoke abcd"} {
		if _, err := Ask(shortDir(t), request); err == nil || !strings.Contains(err.Error(), "invalid control request") {
			t.Errorf("invalid request: %v", err)
		}
	}
	for _, answer := range []string{"partial", strings.Repeat("a", maxControlAnswer)} {
		dir := shortDir(t)
		ln, err := listenControl(dir)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer func() { _ = ln.Close() }()
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(controlTimeout))
			var request [maxControlLine]byte
			_, _ = c.Read(request[:])
			_, _ = io.WriteString(c, answer)
		}()
		if _, err := Ask(dir, "devices"); err == nil {
			t.Fatal("incomplete or oversized answer accepted")
		}
	}
}

func TestControlRejectsOversizedRawRequest(t *testing.T) {
	dir := shortDir(t)
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	go serveControl(context.Background(), ln, func() string { return "invite" }, func() (string, error) { return "{}", nil }, d, &pairings{}, &nodeOwners{roster: d.roster, signer: d.signer}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, nil)
	c, err := net.Dial("unix", filepath.Join(dir, controlName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(controlTimeout))
	_, _ = io.WriteString(c, "revoke "+strings.Repeat("a", maxControlLine)+"\n")
	if b, err := io.ReadAll(c); err == nil && len(b) != 0 {
		t.Fatalf("oversized request answered: %q", b)
	}
}
