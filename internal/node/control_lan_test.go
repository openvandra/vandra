package node

import (
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
)

func TestControlPairIncludesLANLinks(t *testing.T) {
	network := &lanTestNetwork{
		addresses: parseLANAddresses("10.0.0.1", "192.168.1.2"),
		hostName:  "example-node", resolved: parseLANAddresses("10.0.0.1"),
	}
	n := start(t, shortDir(t), func(c *Config) {
		c.LAN = true
		c.hooks = &nodeHooks{lanSetup: func(m *lanManager) {
			m.addresses, m.listen = network.source, network.listen
			m.name, m.resolve = network.name, network.resolve
		}}
	})
	answer, err := Ask(n.dir, "pair")
	if err != nil {
		t.Fatal(err)
	}
	links := strings.Fields(answer)
	if len(links) != 5 {
		t.Fatalf("invite links: %q", answer)
	}
	inv := readInvite(t, links[0])
	port := inv.At[strings.LastIndex(inv.At, ":"):]
	want := make([]string, 0, 4)
	for _, host := range []string{"127.0.0.1", "example-node.local", "10.0.0.1", "192.168.1.2"} {
		inv.At = "http://" + host + port
		want = append(want, inv.Twin(inv.At))
	}
	inv.At = "http://127.0.0.1" + port
	want = append(want, inv.Twin(app.WebApp))
	if answer != strings.Join(want, " ") {
		t.Fatalf("invite answer: %q, want %q", answer, strings.Join(want, " "))
	}
	_ = inviteSecret(t, links[0])
}
