package node

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// knockingNode starts a Node serving one fake local-network address.
func knockingNode(t *testing.T) (*running, *publications, string) {
	t.Helper()
	return knockingNodeWith(t, func(*nodeHooks) {})
}

func knockingNodeWith(t *testing.T, more func(*nodeHooks)) (*running, *publications, string) {
	t.Helper()
	published := &publications{}
	hooks := published.hooks()
	more(hooks)
	network := &lanTestNetwork{addresses: parseLANAddresses("192.168.1.2")}
	ready := make(chan *lanManager, 1)
	hooks.lanSetup = func(m *lanManager) {
		m.addresses, m.listen = network.source, network.listen
		m.name, m.resolve = network.name, network.resolve
		m.debounce, m.pollInterval, m.fallbackInterval = time.Hour, time.Hour, time.Hour
		ready <- m
	}
	n := startWith(t, shortDir(t), Config{hooks: hooks})
	m := <-ready
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	lan := lanServers(m)[netip.MustParseAddr("192.168.1.2")]
	return n, published, "http://" + lan.listener.Addr().String() + "/"
}

func TestJoinByKnockingOnTheLocalNetwork(t *testing.T) {
	n, published, lan := knockingNode(t)
	out := &syncBuffer{}
	result := make(chan error, 1)
	go func() {
		result <- Join(ctx(t), JoinConfig{Dir: shortDir(t), Name: "Laptop", Out: out}, knockLink(lan, n.network, n.key))
	}()
	var code string
	eventually(t, func() bool {
		if line, ok := strings.CutPrefix(out.String(), "Code: "); ok {
			code = line[:6]
			return true
		}
		return false
	})
	eventually(t, func() bool { return len(published.pending()) == 1 })
	pending := published.pending()[0]
	// The knock shows the code its device shows, for a person to compare.
	if pending.Code != code || pending.Name != "Laptop" {
		t.Fatalf("knock published as %+v, the device shows %s", pending, code)
	}
	if !published.manager.AnswerPairing(pending.ID, true) {
		t.Fatal("answer failed")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx(t).Done():
		t.Fatal("join did not finish")
	}
}

func TestKnocksOnlyFromTheLocalNetwork(t *testing.T) {
	n, published, _ := knockingNode(t)
	loopback := "http://" + strings.TrimSuffix(strings.TrimPrefix(n.url, "ws://"), "/ws") + "/"
	c, cancel := context.WithTimeout(ctx(t), 5*time.Second)
	defer cancel()
	if err := Join(c, JoinConfig{Dir: shortDir(t), Name: "Laptop"}, knockLink(loopback, n.network, n.key)); err == nil {
		t.Fatal("knock on the Node's own listener joined")
	}
	if len(published.pending()) != 0 {
		t.Fatal("knock on the Node's own listener asked to be let in")
	}
}
