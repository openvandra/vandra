// Command nsh-identity serves a disposable large signed roster on loopback.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	keywire "github.com/openvandra/keywire/go"
	"log"
	"net/http/httptest"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	output := flag.String("output", "", "synthetic configuration output")
	flag.Parse()
	if *output == "" {
		log.Fatal("output required")
	}
	signer := keywire.NewSigner([32]byte{42})
	network := keywire.GenesisNetwork(signer.Public())
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now)
	must(err)
	key, err := keywire.GenerateKeypair()
	must(err)
	must(roster.Grant(signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: signer.Public(), Noise: key.Public, Name: "Synthetic owner"}))
	for i := 0; i < 220; i++ {
		member, err := keywire.GenerateKeypair()
		must(err)
		must(roster.Grant(signer, keywire.Grant{Kind: keywire.GrantMember, Noise: member.Public, Name: "Synthetic roster member", Meta: []byte(strings.Repeat("x", 200)), Expires: time.Now().Add(time.Hour)}))
	}
	node, err := keywire.New(keywire.Config{App: "vandra", Network: network, Keypair: key, Roster: roster, Signer: signer, Approve: func(context.Context, keywire.Pairing) keywire.Approval { return keywire.Approval{Allow: true} }})
	must(err)
	defer func() { _ = node.Close() }()
	server := httptest.NewServer(node.Knocks())
	defer server.Close()
	data, err := json.Marshal(map[string]string{"url": "ws" + strings.TrimPrefix(server.URL, "http"), "network": hex.EncodeToString(network[:]), "publicKey": hex.EncodeToString(key.Public[:])})
	must(err)
	must(os.WriteFile(*output, data, 0600))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	<-ctx.Done()
}
func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
