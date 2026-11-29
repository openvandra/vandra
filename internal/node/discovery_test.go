package node

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/discovery"
	"github.com/Bowl42/vandra/internal/app"
)

func TestDiscoveryPublishesToEveryRelayAndWithdrawsOnStop(t *testing.T) {
	first, second := discoveryRelay(t), discoveryRelay(t)
	urls := []string{first.url, second.url}
	relays := []testRelay{first, second}
	published := &publications{}
	hooks := published.hooks()
	pages := watchPages(hooks)
	n := startWith(t, shortDir(t), Config{Relays: &urls, hooks: hooks})
	client := &discovery.Client{}
	for _, relay := range relays {
		relay.until(t, func() bool {
			nodes, err := client.Nearby(t.Context(), relay.url)
			return err == nil && len(nodes) == 1 && nodes[0].Key == n.key && len(nodes[0].Info) == 0
		})
	}
	pages(t, len(relays))
	links, code, _, err := published.manager.Invite()
	if err != nil || len(links) != 3 || !discovery.ValidReach(code) {
		t.Fatalf("invite: %v, %q, %v", links, code, err)
	}
	slices.Sort(urls)
	for i, relayURL := range urls {
		inv := readInvite(t, links[i+1])
		if inv.Via != relayURL || inv.Relay == [16]byte{} || inv.At != "" {
			t.Fatalf("relay link: %s", links[i+1])
		}
	}
	for _, relay := range relays {
		relay.until(t, func() bool {
			node, found, err := client.Reach(t.Context(), relay.url, code)
			return err == nil && found && node.Key == n.key
		})
	}
	n.stop()
	for _, relay := range relays {
		relay.until(t, func() bool {
			nodes, err := client.Nearby(t.Context(), relay.url)
			return err == nil && len(nodes) == 0
		})
	}
}

// watchPages has hooks hand over the Node's discovery publisher, and
// returns a wait for it to have learned count relays' pages: an invite
// links through only those, and lists a new reach code each time, so a
// test asks for one only once they are known.
func watchPages(hooks *nodeHooks) func(t *testing.T, count int) {
	publishers := make(chan *discovery.Publisher, 1)
	hooks.publisher = func(p *discovery.Publisher) { publishers <- p }
	return func(t *testing.T, count int) {
		t.Helper()
		publisher := <-publishers
		publishers <- publisher
		for len(publisher.Pages()) < count {
			select {
			case <-publisher.Changed():
			case <-ctx(t).Done():
				t.Fatalf("pages learned: %v", publisher.Pages())
			}
		}
	}
}

// testRelay is a relay serving discovery, and a signal of each listing it
// took or dropped.
type testRelay struct {
	url     string
	changed <-chan struct{}
}

// until checks again only as the relay's listings change: the relay
// limits how often an address may look them up, so polling would soon
// be turned away.
func (r testRelay) until(t *testing.T, check func() bool) {
	t.Helper()
	done := ctx(t).Done()
	for !check() {
		select {
		case <-r.changed:
		case <-done:
			t.Fatalf("%s: condition did not become true", r.url)
		}
	}
}

// watchedDirectory signals as the relay's discovery takes or drops a
// listing.
type watchedDirectory struct {
	keywire.RelayService
	changed chan struct{}
}

func (w watchedDirectory) Serve(s *keywire.RelaySession, st *keywire.Stream) {
	w.RelayService.Serve(s, st)
	w.poke()
}

func (w watchedDirectory) Ended(s *keywire.RelaySession) {
	w.RelayService.Ended(s)
	w.poke()
}

func (w watchedDirectory) poke() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// discoveryRelay serves a relay with discovery and its page.
func discoveryRelay(t *testing.T) testRelay {
	t.Helper()
	directory, err := discovery.New(discovery.Options{Domain: app.Domain, Page: "https://pair.example.test/"})
	if err != nil {
		t.Fatal(err)
	}
	watched := watchedDirectory{RelayService: directory, changed: make(chan struct{}, 1)}
	relay, err := keywire.NewRelay(keywire.RelayConfig{Domain: app.Domain, Services: map[byte]keywire.RelayService{keywire.DiscoveryService: watched}, ClientAddr: directory.ClientAddr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	mux := http.NewServeMux()
	mux.Handle("/nearby", directory.Handler())
	mux.Handle("/reach", directory.Handler())
	mux.Handle("/", relay)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return testRelay{url: "ws" + strings.TrimPrefix(server.URL, "http") + "/", changed: watched.changed}
}

// A relay's page learns that the Node takes a password as soon as it is
// set, and the reach code an open invite gave stays good meanwhile.
func TestDiscoveryTellsThePasswordWithoutDroppingTheReachCode(t *testing.T) {
	relay := discoveryRelay(t)
	urls := []string{relay.url}
	published := &publications{}
	hooks := published.hooks()
	var password app.Password
	var mu sync.Mutex
	hooks.password = func(p app.Password, _ *entry) { mu.Lock(); password = p; mu.Unlock() }
	pages := watchPages(hooks)
	n := startWith(t, shortDir(t), Config{Relays: &urls, hooks: hooks})
	client := &discovery.Client{}
	pages(t, 1)
	links, code, _, err := published.manager.Invite()
	if err != nil || len(links) != 2 || !discovery.ValidReach(code) {
		t.Fatalf("invite: %v, %q, %v", links, code, err)
	}
	mu.Lock()
	p := password
	mu.Unlock()
	if _, err := p.SetPassword("correct horse battery"); err != nil {
		t.Fatal(err)
	}
	relay.until(t, func() bool {
		nodes, err := client.Nearby(t.Context(), urls[0])
		return err == nil && len(nodes) == 1 && nodes[0].Key == n.key && string(nodes[0].Info) == string(passwordInfo)
	})
	node, found, err := client.Reach(t.Context(), urls[0], code)
	if err != nil || !found || node.Key != n.key {
		t.Fatalf("reach code after the password: %v, %v", found, err)
	}
}
