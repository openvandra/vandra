package node

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/fakeagent"
)

// syncBuffer collects output written while the Node runs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type running struct {
	dir      string
	out      *syncBuffer
	url      string
	output   string
	key      keywire.Key
	network  keywire.NetworkID
	inviteID []byte
	secret   []byte
	stop     func()
}

// start runs a Node in dir and parses the pairing link it prints.
func start(t *testing.T, dir string, options ...func(*Config)) *running {
	t.Helper()
	var cfg Config
	for _, option := range options {
		option(&cfg)
	}
	return startWith(t, dir, cfg)
}

func startWith(t *testing.T, dir string, cfg Config) *running {
	t.Helper()
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	cfg.Dir, cfg.Listen = dir, "127.0.0.1:0"
	cfg.Agents = []app.Offered{{ID: "fake", Name: "Fake", Agent: fakeagent.Agent{Dir: t.TempDir()}}}
	cfg.Web, cfg.Out = fstest.MapFS{"index.html": {Data: []byte("ui")}}, out
	cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- Run(ctx, cfg) }()
	var link string
	for deadline := time.Now().Add(5 * time.Second); link == "" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		select {
		case err := <-done:
			cancel()
			t.Fatalf("node stopped before printing its invite: %v", err)
		default:
		}
		for _, f := range strings.Fields(out.String()) {
			if strings.Contains(f, "/invites/") {
				link = f
			}
		}
	}
	if link == "" {
		cancel()
		t.Fatalf("no pairing link in %q", out.String())
	}
	inv := readInvite(t, link)
	var once sync.Once
	r := &running{dir: dir, out: out, url: strings.Replace(inv.At, "http", "ws", 1) + "/ws", output: out.String(), stop: func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("node stopped with %v", err)
			}
		})
	}}
	r.inviteID, r.secret = inv.ID[:], inv.Secret
	r.network, r.key = inv.Network, inv.Key
	t.Cleanup(r.stop)
	return r
}

// client builds a device of network with an empty roster, as a device
// before it pairs: pairing fills its roster. A device admitted another way
// needs memberClient, seeded with the records that admit the Node.
func client(t *testing.T, network keywire.NetworkID, kp keywire.Keypair) *keywire.Network {
	return memberClient(t, network, kp, nil)
}

// memberClient builds a device of network whose roster holds records, so a
// device granted outside a pairing still recognizes the Node and keeps its
// connection. It carries a state extension so it may open state streams and
// a conn sink so a test can hold its connections; Passive, it dials only
// when told, so a connection a test makes over one listener is not replaced
// by the background dialer reaching the Node over another path.
func memberClient(t *testing.T, network keywire.NetworkID, kp keywire.Keypair, records [][]byte) *keywire.Network {
	store := keywire.MemoryRosterStore()
	if len(records) > 0 {
		if err := store.Save(records); err != nil {
			t.Fatal(err)
		}
	}
	roster, err := keywire.OpenRoster(network, store, time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	sink := newConnSink()
	n, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName, Network: network, Keypair: kp, Roster: roster, Limits: keywire.DefaultLimits(), Passive: true, Extensions: []keywire.Extension{emptyStateExtension(t), sink.extension()}})
	if err != nil {
		t.Fatal(err)
	}
	registerSink(n, sink)
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// nodeRoster reads the records a running Node in dir has signed, so a
// device granted out of band (an app key, not a pairing) can seed a roster
// that admits the Node and so recognizes the connection it makes.
func nodeRoster(t *testing.T, dir string) [][]byte {
	t.Helper()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return id.Roster.Records()
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

// shortDir is a directory whose control socket fits the length a socket's
// path may have, which the test's own temporary directory may not.
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "vn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestPairedDeviceSurvivesRestart(t *testing.T) {
	dir := shortDir(t)
	n := start(t, dir)
	kp, _ := keywire.GenerateKeypair()
	c := client(t, n.network, kp)
	if err := c.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("unpaired device admitted")
	}
	conn, err := pairAllowed(t, n, c, n.secret)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	otherKP, _ := keywire.GenerateKeypair()
	if _, err := client(t, n.network, otherKP).Pair(ctx(t), n.url, n.key, n.secret, keywire.PairRequest{Kind: keywire.PairDevice}, nil); err == nil {
		t.Fatal("invite used twice")
	}
	n.stop()

	again := start(t, dir)
	if again.key != n.key || again.network != n.network {
		t.Fatal("identity changed across restart")
	}
	if bytes.Equal(again.secret, n.secret) {
		t.Fatal("invite reused across restart")
	}
	if err := c.Connect(ctx(t), again.url, again.key); err != nil {
		t.Fatalf("paired device refused after restart: %v", err)
	}
}

func TestResolvedNamesWhatExistsAsTheMachineDoes(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, want := resolved(filepath.Join(link, "not", "yet")), filepath.Join(real, "not", "yet"); got != want {
		t.Fatalf("resolved = %s, want %s", got, want)
	}
}
