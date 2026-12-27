// The spike serves only disposable, in-memory identities on loopback.
package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

type observed struct {
	registered atomic.Int32
}

func (o *observed) Registered(s *keywire.RelaySession) { o.registered.Add(1) }
func (o *observed) Ended(s *keywire.RelaySession)      { o.registered.Add(-1) }

func (o *observed) Serve(_ *keywire.RelaySession, st *keywire.Stream) { _ = st.Close() }

func main() {
	output := flag.String("output", "", "fixture configuration file")
	flag.Parse()
	node, err := nodekit.Open(nodekit.MemoryIdentity(), keywire.MemoryRosterStore(), nodekit.Self{Name: "Synthetic spike"}, nil)
	if err != nil {
		log.Fatal(err)
	}
	observer := &observed{}
	relay, err := keywire.NewRelay(keywire.RelayConfig{Services: map[byte]keywire.RelayService{keywire.DiscoveryService: observer}})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = relay.Close() }()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", relay)
	mux.HandleFunc("/registered", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(observer.registered.Load())
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()
	records := make([]string, 0)
	for _, record := range node.Roster.Records() {
		records = append(records, hex.EncodeToString(record))
	}
	data, err := json.Marshal(map[string]any{"url": "ws://" + listener.Addr().String() + "/", "network": hex.EncodeToString(node.Identity.Network[:]), "publicKey": hex.EncodeToString(node.Identity.Keypair.Public[:]), "privateKey": hex.EncodeToString(node.Identity.Keypair.Private[:]), "records": records})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*output, data, 0600); err != nil {
		log.Fatal(err)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
}
