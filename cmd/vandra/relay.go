package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

type stringFlags []string

func (s *stringFlags) String() string         { return fmt.Sprint([]string(*s)) }
func (s *stringFlags) Set(value string) error { *s = append(*s, value); return nil }

func runRelay(args []string) error {
	fl := flag.NewFlagSet("relay", flag.ContinueOnError)
	listen := fl.String("listen", ":8443", "address to serve the relay on")
	cert := fl.String("tls-cert", "", "PEM certificate chain")
	key := fl.String("tls-key", "", "PEM private key")
	keyFile := fl.String("key-file", "", "persist the relay's Noise key in this file")
	page := fl.String("page", "", "the web page at which devices pair through this relay, such as https://example.com/; its origin may look up Nodes here")
	stunAddr := fl.String("stun", fmt.Sprintf(":%d", keywire.STUNPort), "UDP address to answer STUN on, at the relay's host and this port as devices expect; empty for none")
	clientIP := fl.String("client-ip-header", "", "header in which the proxy in front gives the client's address (needs -trusted-proxy)")
	var networks stringFlags
	fl.Var(&networks, "network", "admit only this network id (repeatable, hex)")
	var proxies stringFlags
	fl.Var(&proxies, "trusted-proxy", "address or CIDR of a proxy whose client-ip-header is trusted (repeatable)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return errors.New("relay takes no positional arguments")
	}
	if (*cert == "") != (*key == "") {
		return errors.New("TLS certificate and key must be set together")
	}
	cfg := keywire.RelayConfig{Domain: app.Domain, Log: slog.Default()}
	for _, raw := range networks {
		b, err := hex.DecodeString(raw)
		if err != nil || len(b) != 32 {
			return errors.New("network must be a 32-byte hex id")
		}
		cfg.Networks = append(cfg.Networks, keywire.NetworkID(b))
	}
	if *keyFile != "" {
		var err error
		cfg.Keypair, err = relayKey(*keyFile)
		if err != nil {
			return err
		}
	}
	// Discovery lets the official web app, and the page if given, look up
	// Nodes here; Nodes that register with this relay learn the page.
	origins, err := discoveryOrigins(*page)
	if err != nil {
		return err
	}
	opts := discovery.Options{Domain: app.Domain, Page: *page, Origins: origins}
	if *clientIP != "" {
		opts.ClientIPHeader = *clientIP
		for _, raw := range proxies {
			p, err := trustedProxy(raw)
			if err != nil {
				return err
			}
			opts.TrustedProxies = append(opts.TrustedProxies, p)
		}
	}
	disc, err := discovery.New(opts)
	if err != nil {
		return err
	}
	cfg.Services = map[byte]keywire.RelayService{keywire.DiscoveryService: disc}
	cfg.ClientAddr = disc.ClientAddr
	relay, err := keywire.NewRelay(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = relay.Close() }()
	stunErr := make(chan error, 1)
	if *stunAddr != "" {
		stunConn, err := net.ListenPacket("udp", *stunAddr)
		if err != nil {
			return err
		}
		defer func() { _ = stunConn.Close() }()
		go func() { stunErr <- keywire.ServeSTUN(stunConn) }()
	}
	server := &http.Server{Addr: *listen, Handler: relayHandler(relay, disc), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := stopContext()
	defer stop(nil)
	done := make(chan error, 1)
	go func() {
		if *cert != "" {
			done <- server.ListenAndServeTLS(*cert, *key)
		} else {
			done <- server.ListenAndServe()
		}
	}()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case err := <-stunErr:
		return err
	case <-ctx.Done():
	}
	_ = relay.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}

// relayHandler serves the relay on every path and discovery's lookups,
// which a page makes before the relay sees them.
func relayHandler(relay *keywire.Relay, disc *discovery.Relay) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { relayHealth(w, relay) })
	mux.Handle("/", relay)
	mux.Handle("/nearby", disc.Handler())
	mux.Handle("/reach", disc.Handler())
	return mux
}

// discoveryOrigins are the origins whose pages may look up Nodes here: the
// official web app's, always, and page's when given.
func discoveryOrigins(page string) ([]string, error) {
	origins := []string{app.WebApp}
	if page == "" {
		return origins, nil
	}
	origin, err := pageOrigin(page)
	if err != nil {
		return nil, err
	}
	if origin != app.WebApp {
		origins = append(origins, origin)
	}
	return origins, nil
}

// pageOrigin is the scheme://host[:port] of a page URL, which a browser
// sends as the Origin of the lookups it makes.
func pageOrigin(page string) (string, error) {
	u, err := url.Parse(page)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("page must be an http or https URL naming only an origin")
	}
	return u.Scheme + "://" + u.Host, nil
}

// trustedProxy parses an address or CIDR into a prefix.
func trustedProxy(raw string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(raw); err == nil {
		return p, nil
	}
	a, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("trusted proxy %q is not an address or CIDR", raw)
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// relayHealth reports liveness without naming any Network or Node.
func relayHealth(w http.ResponseWriter, relay *keywire.Relay) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		OK       bool   `json:"ok"`
		Version  string `json:"version"`
		Sessions int    `json:"sessions"`
	}{true, buildVersion(), relay.Sessions()})
}

func relayKey(path string) (keywire.Keypair, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		kp, err := keywire.GenerateKeypair()
		if err != nil {
			return kp, err
		}
		b, err := json.Marshal(kp)
		if err != nil {
			return kp, err
		}
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return kp, err
		}
		_, err = out.Write(b)
		closeErr := out.Close()
		if err == nil {
			err = closeErr
		}
		return kp, err
	}
	if err != nil {
		return keywire.Keypair{}, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return keywire.Keypair{}, err
	}
	if len(b) > 4096 {
		return keywire.Keypair{}, errors.New("relay key file is too large")
	}
	var kp keywire.Keypair
	if err := json.Unmarshal(b, &kp); err != nil {
		return kp, fmt.Errorf("invalid relay key file: %w", err)
	}
	if kp == (keywire.Keypair{}) {
		return kp, errors.New("empty relay key file")
	}
	return kp, nil
}
