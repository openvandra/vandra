package node

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
)

// ExitConfig deliberately has no application, session, web or admission configuration.
type ExitConfig struct {
	Dir, Listen string
	LAN         bool
	HTTPS       *HTTPSConfig
	Relays      *[]string
	Start       func(context.Context) (ExitServices, error)
	Log         *slog.Logger
}

// ExitServices are started only once the process owns its state directory.
type ExitServices struct {
	Server exit.Server
	Status func(context.Context) (string, error)
	Close  func()
	Reload func() error
	Policy func([]exit.LendingPolicy) error
}

type ExitRequest struct {
	Command   string
	Label     string
	Entries   []*apppb.ExitEntry
	Days      int
	ExpiresMs int64
	Policy    []exit.LendingPolicy
}

// RunExit reuses the Node's identity and reachability managers, with only
// a bridge State extension and a local, owner-only command socket.
func RunExit(ctx context.Context, cfg ExitConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	control, err := listenControl(cfg.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	id, err := loadIdentityFor(cfg.Dir, nodekit.Self{Name: "Exit"})
	if err != nil {
		return err
	}
	services, err := cfg.Start(ctx)
	if err != nil {
		return err
	}
	defer services.Close()
	host, err := exit.OpenHost(cfg.Dir)
	if err != nil {
		return err
	}
	host.Server = services.Server
	host.Server.Grants = host
	memory, err := state.NewMemStore(state.MemLimits{Rows: 1, Bytes: 4096, Collections: 1})
	if err != nil {
		return err
	}
	srv, err := state.Open(ctx, state.Options{Store: memory, Authorize: host.Authorize})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	if err = srv.HandleQuery("bridges.engines", exit.Lister{Server: host.Server}, state.Guests); err != nil {
		return err
	}
	if err = srv.HandleChannel("bridge.turn", host.Server.ServeRemote, state.Guests); err != nil {
		return err
	}
	relays, err := newRelaysManager(cfg.Dir, cfg.Relays)
	if err != nil {
		return err
	}
	endpoints := newEndpointPublisher(cfg.Dir, id, cfg.Log)
	endpoints.setRelays(relays.URLs())
	network, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName, Network: id.Network, Keypair: id.Keypair, Signer: id.Signer, Roster: id.Roster, Guests: host, AnonymousGuestsOnly: true, MapPorts: true, STUN: publicSTUN, Relays: relays.URLs, Extensions: []keywire.Extension{srv.Extension()}})
	if err != nil {
		return err
	}
	defer func() { _ = network.Close() }()
	host.Bind(network)
	go func() {
		for {
			stream, err := network.AcceptStream(ctx)
			if err != nil {
				return
			}
			stream.Reset(keywire.CodeCancel)
		}
	}()
	listen := cfg.Listen
	listenFile := filepath.Join(cfg.Dir, "listen")
	if cfg.Listen == "127.0.0.1:0" {
		if b, err := os.ReadFile(listenFile); err == nil {
			listen = string(b)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	if cfg.Listen == "127.0.0.1:0" {
		if err := writeFile(listenFile, []byte(ln.Addr().String())); err != nil {
			return err
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/ws", network)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: readHeaderTimeout, BaseContext: func(net.Listener) context.Context { return ctx }}
	https := newHTTPSManager(ctx, cfg.Dir, mux, cfg.Log, endpoints.setHTTPS)
	defer https.Close()
	if err = https.start(cfg.HTTPS); err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	lan := newLANManager(ctx, cfg.Dir, port, mux, cfg.Log, endpoints.setLAN)
	lan.networkChanged = network.NetworkChanged
	defer lan.Close()
	if err = lan.start(cfg.LAN); err != nil {
		return err
	}
	host.Reach = func() (*apppb.ExitOffer, error) {
		if err := endpoints.flush(); err != nil {
			return nil, err
		}
		reach := (shareNetwork{id}).ShareReach()
		bases := inviteBases(ln.Addr(), https.Info().URL, reach.Endpoints, lan.Info().URLs)
		bases = slices.DeleteFunc(bases, func(base string) bool {
			u, err := url.Parse(base)
			if err != nil {
				return true
			}
			ip := net.ParseIP(u.Hostname())
			return ip != nil && ip.IsUnspecified()
		})
		if len(bases) > 16 {
			bases = bases[:16]
		}
		return &apppb.ExitOffer{Network: id.Network[:], HostKey: id.Keypair.Public[:], Endpoints: bases, Relays: reach.Relays, Name: "Exit"}, nil
	}
	errs := make(chan error, 1)
	go func() {
		if err := server.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			select {
			case errs <- err:
			default:
			}
		}
	}()
	go serveExitControl(ctx, control, host, services.Status, services.Reload, services.Policy, endpoints.notify)
	go endpoints.run(ctx)
	cfg.Log.Info("Exit is serving", "address", ln.Addr().String())
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = server.Shutdown(shutdown)
	return err
}
