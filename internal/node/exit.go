package node

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
)

// ExitConfig deliberately has no application, session, web or admission configuration.
type ExitConfig struct {
	Dir, Listen string
	// Name is what borrowers call the Exit; empty is this machine's name.
	// A supervising Node tells its own over the control socket.
	Name string
	// HideEngineErrors starts the Exit telling borrowers a failure only in
	// its own words; a supervising Node may change it over the socket.
	HideEngineErrors bool
	LAN              bool
	// NodeHosted is an Exit a Node supervises and lends from. It serves
	// without a LAN address until one appears, and its relays are the
	// Node's, which change over the control socket.
	NodeHosted bool
	HTTPS      *HTTPSConfig
	Relays     *[]string
	Start      func(context.Context) (ExitServices, error)
	Log        *slog.Logger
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
	// NoExpiry asks for a grant that does not end until revoked.
	NoExpiry bool
	Policy   []exit.LendingPolicy
	Name     string
	// HideEngineErrors is the "errors" command's choice.
	HideEngineErrors bool
	// Relays is the "relays" command's list.
	Relays []string `json:",omitempty"`
}

// All shutdown work shares a single deadline. HTTP drains in parallel with
// the engines. Leave room for usage writes, service cleanup and process exit.
const (
	exitWriteBudget = 1750 * time.Millisecond
	exitCloseBudget = time.Second
	exitStopLimit   = exit.TurnStopLimit + exitWriteBudget + exitCloseBudget
	exitChildWait   = exitStopLimit + 1500*time.Millisecond
)

// RunExit reuses the Node's identity and reachability managers, with only
// a bridge State extension and a local, owner-only command socket.
func RunExit(ctx context.Context, cfg ExitConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runExit(ctx, cancel, cfg) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	// Include the deferred closes. A blocked store or plugin must not extend
	// the process lifetime past the supervisor's kill deadline.
	select {
	case err := <-done:
		return err
	case <-time.After(exitStopLimit):
		return errors.New("timed out shutting down the Exit")
	}
}

func runExit(ctx context.Context, cancel context.CancelFunc, cfg ExitConfig) error {
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	lock, err := lockDir(cfg.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	cfg.Dir = lock.Dir()
	control, err := listenControlLocked(lock)
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	if err := lock.verify(); err != nil {
		return err
	}
	id, err := loadIdentityFor(cfg.Dir, nodekit.Self{Name: "Exit"})
	if err != nil {
		return err
	}
	if err := lock.verify(); err != nil {
		return err
	}
	services, err := cfg.Start(ctx)
	if err != nil {
		return err
	}
	// Keep plugin termination armed through services.Close, including idle plugins.
	var disarm []func()
	defer func() {
		for _, stop := range disarm {
			stop()
		}
	}()
	defer services.Close()
	host, err := exit.OpenHost(cfg.Dir)
	if err != nil {
		return err
	}
	name := cfg.Name
	if name == "" {
		name = nodeName()
	}
	if err = host.SetName(name); err != nil {
		return err
	}
	host.SetHideEngineErrors(cfg.HideEngineErrors)
	host.Server = services.Server
	host.Server.Grants = host
	host.Server.HideEngineErrors = host.HidesEngineErrors
	memory, err := state.NewMemStore(state.MemLimits{Rows: 1, Bytes: 4096, Collections: 1})
	if err != nil {
		return err
	}
	srv, err := state.Open(ctx, state.Options{Store: memory, Authorize: host.Authorize})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	if err = srv.HandleQuery("bridge.engines", exit.Lister{Server: host.Server}, state.Guests); err != nil {
		return err
	}
	if err = srv.HandleChannel("bridge.turn", host.Server.ServeRemote, state.Guests); err != nil {
		return err
	}
	if err = srv.HandleChannel("bridge.resume", host.Server.ServeResume, state.Guests); err != nil {
		return err
	}
	if err = srv.HandleQuery("exit.addresses", exit.ReachQuery{Host: host}, state.Guests); err != nil {
		return err
	}
	if err = srv.HandleQuery("exit.renew", exit.ShareQuery{Host: host}, state.Guests); err != nil {
		return err
	}
	if cfg.NodeHosted && cfg.Relays == nil {
		// None from the Node is none, not a standalone Exit's saved list.
		cfg.Relays = &[]string{}
	}
	relays, err := newRelaysManager(cfg.Dir, cfg.Relays)
	if err != nil {
		return err
	}
	endpoints := newEndpointPublisher(cfg.Dir, id, cfg.Log)
	endpoints.setRelays(relays.URLs())
	ln, err := listenExit(cfg.Dir, cfg.Listen)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	mux := http.NewServeMux()
	https := newHTTPSManager(ctx, cfg.Dir, mux, cfg.Log, endpoints.setHTTPS)
	defer https.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	lan := newLANManager(ctx, cfg.Dir, port, mux, cfg.Log, endpoints.setLAN)
	defer lan.Close()
	lan.waitForAddress = cfg.NodeHosted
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
		bases, offeredRelays := exitOfferAddresses(bases, relays.URLs())
		return &apppb.ExitOffer{Network: id.Network[:], HostKey: id.Keypair.Public[:], Endpoints: bases, Relays: offeredRelays}, nil
	}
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
	mux.Handle("/ws", network)
	server := &http.Server{ErrorLog: bridge.PrivateHTTPLog, Handler: mux, ReadHeaderTimeout: readHeaderTimeout, BaseContext: func(net.Listener) context.Context { return ctx }}
	defer func() {
		host.CancelTurns()
		cancel()
		for _, offered := range host.Server.Engines.Offered() {
			if p, ok := host.Server.Engines.Engine(offered.ID).(interface{ BeginShutdownWithin(time.Duration) func() }); ok {
				disarm = append(disarm, p.BeginShutdownWithin(exit.PluginGrace))
			}
		}
		shutdown, stop := context.WithTimeout(context.Background(), exit.PluginGrace)
		defer stop()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
		host.StopTurns()
	}()
	lan.networkChanged = network.NetworkChanged
	if err = https.start(cfg.HTTPS); err != nil {
		return ErrExitTLS
	}
	if err = lan.start(cfg.LAN); err != nil {
		return err
	}
	startExitLocality(ctx, id, ln, lan.Info().Enabled, cfg.Log)
	errs := make(chan error, 1)
	go func() {
		if err := server.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			select {
			case errs <- err:
			default:
			}
		}
	}()
	var followRelays func([]string) error
	if cfg.NodeHosted {
		relays.changed = func(urls []string) {
			endpoints.setRelays(urls)
			network.NetworkChanged()
		}
		followRelays = relays.follow
	}
	var bg sync.WaitGroup
	bg.Go(func() {
		serveExitControl(ctx, control, host, exitReachStatus(cfg.Dir, host, relays.URLs, services.Status), services.Reload, services.Policy, endpoints.notify, followRelays)
	})
	bg.Go(func() { endpoints.run(ctx) })
	defer func() {
		// Stop accepting new control requests and wait for in-flight writes
		// and background endpoint updates before releasing the directory lock.
		cancel()
		_ = control.Close()
		bg.Wait()
	}()
	cfg.Log.Info("Exit is serving", "address", ln.Addr().String())
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	return err
}

// Offers remain readable by clients predating complete Network relay lists.
func exitOfferAddresses(endpoints, relays []string) ([]string, []string) {
	endpoints = endpoints[:min(len(endpoints), 16-min(2, len(relays)))]
	return endpoints, relays[:min(len(relays), 16-len(endpoints))]
}
