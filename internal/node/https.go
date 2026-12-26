package node

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/bridge"
)

const (
	readHeaderTimeout        = 10 * time.Second
	certificateCheckInterval = 5 * time.Second
)

// HTTPSConfig adds a TLS listener serving the same web client and transport.
type HTTPSConfig struct {
	// Listen is the TCP address for HTTPS, such as :7443.
	Listen string `json:"listen"`
	// CertFile is the PEM certificate chain, reloaded when the files change.
	CertFile string `json:"certFile"`
	// KeyFile is the PEM private key matching CertFile.
	KeyFile string `json:"keyFile"`
}

type httpsServer struct {
	*http.Server
	listener net.Listener
	reloader *certificateReloader
	done     chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
}

func listenHTTPS(ctx context.Context, cancel context.CancelFunc, cfg HTTPSConfig, r *certificateReloader, handler http.Handler) (*httpsServer, error) {
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.getCertificate}
	return &httpsServer{
		Server: &http.Server{ErrorLog: bridge.PrivateHTTPLog, Handler: handler, ReadHeaderTimeout: readHeaderTimeout, TLSConfig: tlsConfig,
			BaseContext: func(net.Listener) context.Context { return ctx }},
		listener: tls.NewListener(ln, tlsConfig), reloader: r, done: make(chan struct{}),
		ctx: ctx, cancel: cancel,
	}, nil
}

func (s *httpsServer) stop() {
	s.cancel()
	s.shutdown()
}

func (s *httpsServer) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.Shutdown(ctx)
	_ = s.Close()
	<-s.done
}

func httpsInviteBase(address net.Addr, names []string) string {
	_, port, _ := net.SplitHostPort(address.String())
	for _, host := range names {
		if host == "" || strings.Contains(host, "*") {
			continue
		}
		if port != "443" {
			host = net.JoinHostPort(host, port)
		}
		return "https://" + host + "/"
	}
	return ""
}

// inviteBases are the URLs a browser can open the Node at, plain first,
// then those the owner set it to be reached at, as a public name.
func inviteBases(plain net.Addr, secureURL string, endpoints, lanURLs []string) []string {
	bases := []string{"http://" + plain.String() + "/"}
	add := func(base string) {
		if base != "" && !slices.Contains(bases, base) {
			bases = append(bases, base)
		}
	}
	add(secureURL)
	for _, e := range endpoints {
		add(endpointBase(e))
	}
	for _, base := range lanURLs {
		add(base)
	}
	return bases
}

// endpointBase is the page a browser opens for a normalized endpoint, as
// ws://host/ws for http://host/.
func endpointBase(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Path != "/ws" {
		return ""
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	default:
		return ""
	}
	u.Path = "/"
	return u.String()
}

func servingAddresses(bases []string) string {
	addresses := make([]string, len(bases))
	for i, base := range bases {
		addresses[i] = strings.TrimSuffix(base, "/")
	}
	return strings.Join(addresses, " and ")
}
