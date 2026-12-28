// Package node assembles a Node: its identity and paired devices, the
// state store, the protocol server, the application and an agent, served
// over HTTP and optionally HTTPS.
package node

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/keywire/go/observe"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/keywire/go/state/sqlitestore"
	"github.com/openvandra/vandra/internal/admission"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/node/sqlitedb"
	"github.com/openvandra/vandra/internal/node/transcriptcache"
	"github.com/openvandra/vandra/internal/webui"
	_ "modernc.org/sqlite"
)

// inviteTTL bounds how long an invite stays usable.
const inviteTTL = 10 * time.Minute

// appName identifies Vandra to keywire: devices of different applications
// never connect.
const appName = "vandra"

// presenceService is the extension service Vandra watches member
// connections on, for the device list's presence; it carries no streams of
// its own. The State runs on state.DefaultService (16).
const presenceService = 17

type Config struct {
	ProcessText   app.TextProcessor
	SessionLimits app.SessionLimits
	// AdmissionPlugins declares external admission verifier commands.
	AdmissionPlugins []AdmissionPlugin
	RouterPlugins    []RouterPlugin
	// Dir holds the Node's identity, paired devices and state.
	Dir string
	// Scratch holds the directories of sessions in no project, by day;
	// empty puts them in Dir.
	Scratch string
	// Listen is the TCP address to serve on, such as 127.0.0.1:7878.
	Listen string
	// NetworkName seeds the genesis owner's unnamed Network; empty uses the OS account.
	NetworkName string
	// HTTPS optionally serves the web client and transport over TLS as well.
	HTTPS *HTTPSConfig
	// PairingTrustedHosts lists Node addresses at which browsers may request pairing.
	PairingTrustedHosts string
	// Relays, when given, fixes the registration URLs for this run.
	Relays *[]string
	// Exit, when given, fixes participation in Exits for this run.
	Exit *bool
	// Witness runs the Node for its consensus group only: no sessions,
	// agents, Exit or plugins.
	Witness bool
	// ExitEnv carries the selected native homes and scoped Claude sign-in.
	ExitEnv []string
	// LAN, when true, turns on serving the local network and cannot be
	// changed while the Node runs.
	LAN bool
	// LANByDefault serves the local network until the owner turns it
	// off: a phone on the same network is the device most pair first.
	LANByDefault bool
	// LANAPI, when true, has the API (/api and /mcp) answer plain HTTP from
	// private and link-local addresses, and cannot be changed while the
	// Node runs.
	LANAPI bool
	// Agents are the agents sessions can run with.
	Agents []app.Offered
	// Holder and BrowserPipe hold the browser while the Node
	// restarts; see app.App.
	Holder, BrowserPipe []string
	// Missing are the agents it looked for and did not find installed.
	Missing []app.Missing
	// ManageAgents, if set, has the Node manage the agents it runs, beside
	// Agents.
	ManageAgents *app.AgentManagement
	// Prices, when true, has the Node read the models' prices from the
	// source chosen on the web; otherwise it uses those built in.
	Prices bool
	// ListModels has the Node ask its endpoint providers for the models
	// they list, every while.
	ListModels bool
	// Web is the web client, served at the root.
	Web fs.FS
	// Out receives the pairing link printed at startup; with none, there is
	// no invite until one is requested.
	Out io.Writer
	Log *slog.Logger
	// Built is when the build was committed, in unix seconds; 0 for a
	// build that does not say. The newest build of the Network's Nodes
	// does the Network's chores.
	Built int64
	// Updates, when set, has the Node look for signed releases of itself
	// and install one when a client asks.
	Updates *UpdateConfig
	// Version is the build version reported by health checks; when empty,
	// Updates.Version is used if set.
	Version string
	// Runner names what started the Node ("app", "service", or "manual").
	Runner string
	// Service names the service manager ("launchd", "systemd", "schtasks")
	// when Runner is "service".
	Service string
	// OnReady, when set, runs once the Node is serving and answering health checks.
	OnReady func()

	disablePeerDialer bool
	// isolated keeps the Node from mapping ports, asking STUN servers and
	// finding or telling others where it is.
	isolated    bool
	pairTimeout time.Duration
	hooks       *nodeHooks
}

// Run serves the Node until ctx ends, then stops the application, which
// interrupts running turns.
func Run(ctx context.Context, cfg Config) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	trustedPairing, err := parseTrustedPairingHosts(cfg.PairingTrustedHosts)
	if err != nil {
		return fmt.Errorf("VANDRA_PAIRING_TRUSTED_HOSTS: %w", err)
	}
	var outMu sync.Mutex
	printOut := func(format string, args ...any) {
		if cfg.Out != nil {
			outMu.Lock()
			defer outMu.Unlock()
			_, _ = fmt.Fprintf(cfg.Out, format, args...)
		}
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	// Hold the directory lock across the full lifecycle so no second writer
	// can enter during startup, serving, or deferred database shutdown.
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
	id, err := loadIdentity(cfg.Dir)
	if err != nil {
		return err
	}
	if err := seedNetworkName(id, cfg.NetworkName, accountNetworkName); err != nil {
		return err
	}
	endpoints := newEndpointPublisher(cfg.Dir, id, cfg.Log)
	relays, err := newRelaysManager(cfg.Dir, cfg.Relays)
	if err != nil {
		return err
	}
	endpoints.setRelays(relays.URLs())
	devs, err := loadDevices(cfg.Dir, id, endpoints)
	if err != nil {
		return err
	}
	if err := lock.verify(); err != nil {
		return err
	}
	if err := sqlitedb.PrivateFile(filepath.Join(cfg.Dir, "node.db")); err != nil {
		return err
	}
	db, err := openStateDB(cfg.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := renumberStateSchema(ctx, db); err != nil {
		return err
	}
	durable, err := sqlitestore.Open(ctx, db, sqlitestore.Options{})
	if err != nil {
		return err
	}
	defer func() { _ = durable.Close() }()
	application := app.New(cfg.Agents...)
	application.ProcessText = cfg.ProcessText
	if cfg.Updates != nil {
		application.Version = cfg.Updates.Version
	}
	application.CommandResult = durable.OutcomeResult
	application.SessionLimits = cfg.SessionLimits
	if cfg.ManageAgents != nil {
		managed := *cfg.ManageAgents
		if launch := managed.Launch; launch != nil {
			managed.Launch = func(ctx context.Context, l app.AgentLaunch) (app.Agent, error) {
				if err := lock.verify(); err != nil {
					return nil, err
				}
				return launch(ctx, l)
			}
		}
		application.ManageAgents = &managed
	}
	srv, err := state.Open(ctx, state.Options{
		Store:        durable,
		Collections:  application.Collections(),
		Feeds:        application.Feeds(),
		Limits:       app.Limits(),
		QueryTimeout: app.QueryTimeout,
		OnRefused:    application.GuestRefused,
		OnSubscribed: application.GuestSubscribed,
		Authorize:    application.Authorize,
	})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	if err := migrateLegacyState(ctx, db, srv, application.Collections()); err != nil {
		return err
	}
	// Importing session edges requires the roster identity before the
	// transport is ready. No clients can call the Node during registration.
	nodes, stopNodes, err := newAppNodes(id, nil)
	if err != nil {
		return err
	}
	defer stopNodes()
	application.Nodes = nodes
	if err := application.Register(srv); err != nil {
		return err
	}
	if err := application.ConfigureExits(ctx, cfg.Exit); err != nil {
		return err
	}
	application.Missing = cfg.Missing
	application.Network = networkSettings{id}
	application.Scratch = cfg.Scratch
	application.StateDir = resolved(cfg.Dir)
	if application.Scratch == "" {
		application.Scratch = filepath.Join(cfg.Dir, "scratch")
	}
	// Directories under these are named as the machine resolves them, as
	// sessions' directories are.
	application.Scratch = resolved(application.Scratch)
	application.DataDir = cfg.Dir
	application.Worktrees = resolved(filepath.Join(cfg.Dir, "worktrees"))
	application.Secrets = filepath.Join(cfg.Dir, "secrets")
	application.Consensus = filepath.Join(cfg.Dir, "consensus")
	application.Witness = cfg.Witness
	application.BridgesAddr = filepath.Join(cfg.Dir, "bridges.addr")
	application.Cloudflare = cloudflareDeployer{}
	application.CloudflareFile = filepath.Join(cfg.Dir, "cloudflare.json")
	application.VoiceFile = filepath.Join(cfg.Dir, "voice.json")
	application.Build = cfg.Built
	application.Uploads = UploadsDir(cfg.Dir)
	application.Favicons = filepath.Join(cfg.Dir, "favicons")
	application.Browser = filepath.Join(cfg.Dir, "browser")
	application.Holder, application.BrowserPipe = cfg.Holder, cfg.BrowserPipe
	application.TerminalHolds = HoldsDir(cfg.Dir)
	if cache, err := transcriptcache.Open(filepath.Join(cfg.Dir, "cache.db")); err != nil {
		cfg.Log.Error("opening the transcript cache failed; search is off", "err", err)
	} else {
		defer func() { _ = cache.Close() }()
		application.SearchIndex = cache
		application.TranscriptIndex = cache
	}
	application.LedgerCache = filepath.Join(cfg.Dir, "ledger")
	application.ListModels = cfg.ListModels
	if cfg.Prices {
		application.PriceCache = filepath.Join(cfg.Dir, "prices")
	}
	if home, err := os.UserHomeDir(); err == nil {
		application.Home = filepath.Clean(home)
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	plan := shipped(cfg, exe)
	cfg.RouterPlugins = plan.routers
	if err := startRouters(ctx, application, cfg); err != nil {
		return err
	}
	defer closeRouters(application)
	cfg.AdmissionPlugins = plan.admission
	settings, err := loadAdmissionSettings(cfg.Dir)
	if err != nil {
		return err
	}
	if len(cfg.AdmissionPlugins) >= maxAdmissionPlugins {
		return errors.New("node: too many admission plugins")
	}
	waiting := &pairings{wait: pairingAppears}
	waiting.init()
	publishState(ctx, application, devs, waiting, cfg)
	password := &entry{}
	if plan.password {
		if password, err = loadEntry(cfg.Dir); err != nil {
			cfg.Log.Error("password admission plugin unavailable", "err", err)
			password = &entry{}
		}
	}
	if password.plugin != nil {
		defer password.plugin.Close()
	}
	hub := newPairingHub(waiting, password, devs, cfg.Log, func() {
		// A device just let in pulls a record it can dial: one paired
		// through a relay has no other way back than the relays it names.
		if err := endpoints.flush(); err != nil {
			cfg.Log.Error("publishing endpoints failed", "err", err)
		}
	}, func(p keywire.Pairing) {
		// A pairing waits for a person; show the code to compare and how
		// to allow it, in Vandra or on the console.
		who := "A device asks to pair"
		if p.Request.Kind == keywire.PairNode {
			who = fmt.Sprintf("Node %q asks to join as an owner", p.Request.Name)
		}
		printOut("%s. Code: %s. Allow it in Vandra or with `vandra pair allow %s`.\n", who, p.Code, p.Code)
	})
	seenAdmission := map[string]bool{"password": true}
	for _, spec := range cfg.AdmissionPlugins {
		if seenAdmission[spec.ID] {
			return fmt.Errorf("node: duplicate admission plugin %q", spec.ID)
		}
		seenAdmission[spec.ID] = true
		plugin, err := admission.Start(ctx, spec.ID, spec.Argv, filepath.Join(cfg.Dir, "admission", spec.ID))
		if err != nil {
			cfg.Log.Error("admission plugin unavailable", "plugin", spec.ID, "err", err)
			continue
		}
		defer plugin.Close()
		if err := settings.add(ctx, plugin); err != nil {
			cfg.Log.Error("admission configuration unavailable", "plugin", spec.ID)
		}
		hub.admission.plugins = append(hub.admission.plugins, &admissionVerifier{plugin: plugin, enabled: func() bool { return settings.enabled(plugin.ID()) }})
	}

	// A fresh invite at startup, to print below, where there is somewhere
	// to print it.
	var startupInvite keywire.Invite
	if cfg.Out != nil {
		if startupInvite, _, err = hub.open(inviteTTL); err != nil {
			return err
		}
	}
	stun := publicSTUN
	if cfg.isolated {
		stun = nil
	}
	limits := keywire.DefaultLimits()
	if cfg.pairTimeout != 0 {
		limits.PairTimeout = cfg.pairTimeout
		// PairIdle must stay shorter than PairTimeout; keep it below a
		// timeout set small for a test.
		limits.PairIdle = min(limits.PairIdle, limits.PairTimeout/3)
	}
	// presence watches member connections for the device list; it carries
	// no streams, and leaves guests to the State's own extension.
	presence := keywire.Extension{
		Service: presenceService,
		Serve:   func(_ *keywire.Conn, st *keywire.Stream) { st.Reset(1) },
		Guests:  true,
		Connected: func(c *keywire.Conn, _ bool) {
			peer := c.Peer()
			if peer.Role == keywire.RoleGuest {
				// A guest of another Network is recorded while it is
				// connected, so its access is audited and its session's
				// guest count is current; off the connection goroutine,
				// which Connected may not block.
				path := "direct"
				if peer.Relayed {
					path = "relayed"
				}
				go func() {
					if err := application.GuestConnected(ctx, peer, path); err != nil {
						cfg.Log.Error("recording a guest failed", "err", err)
						return
					}
					<-c.Done()
					if err := application.GuestDisconnected(context.WithoutCancel(ctx), peer, path); err != nil {
						cfg.Log.Error("recording a guest failed", "err", err)
					}
				}()
				return
			}
			// Past the bound on live connections a device is let go, as
			// one more would go unwatched.
			if !devs.track(c) {
				_ = c.Close()
				return
			}
			// Seeing a device may renew it and write its last seen.
			go func() {
				if err := devs.seen(peer.Key); err != nil {
					cfg.Log.Error("updating device failed", "err", err)
				}
			}()
		},
	}
	// Each guest Network's revocations, which its devices push, are kept
	// so that a device it revoked is refused here too.
	guestRosters := filepath.Join(cfg.Dir, "guest-rosters")
	if err := os.MkdirAll(guestRosters, 0o700); err != nil {
		return err
	}
	network, err := keywire.New(keywire.Config{Domain: app.Domain,
		App:      appName,
		Passive:  cfg.disablePeerDialer,
		MapPorts: !cfg.isolated,
		STUN:     stun,
		Relays:   relays.URLs,
		// Why connections and streams end, without content.
		Observer: observe.Log(slog.Default()),
		Network:  id.Network,
		Keypair:  id.Keypair,
		Roster:   id.Roster,
		Signer:   id.Signer,
		Invites:  hub.list,
		Approve:  hub.approve,
		// A knock through a relay waits for a person to compare its code, as
		// one on the local network does; devices found nearby or by a reach
		// code knock this way.
		RelayPairing: keywire.RelayPairInvite | keywire.RelayPairKnock,
		Limits:       limits,
		Guests:       application,
		GuestRosters: nodekit.GuestRosterDir(guestRosters),
		OnGuestRosterError: func(_ keywire.NetworkID, code string, err error) {
			cfg.Log.Error("a guest Network's revocations failed", "code", code, "err", err)
		},
		Extensions: []keywire.Extension{srv.Extension(), presence},
	})
	if err != nil {
		return err
	}
	defer func() { _ = network.Close() }()
	go app.RefuseRawStreams(ctx, network)
	publisher, err := discovery.NewPublisher(network, discovery.PublisherOptions{
		OnError: func(url string, err error) {
			cfg.Log.Error("publishing discovery failed", "relay", app.RelayHost(url), "err", app.RelayDiagnostic(err.Error()))
		},
	})
	if err != nil {
		return err
	}
	defer publisher.Close()
	if cfg.hooks != nil && cfg.hooks.publisher != nil {
		cfg.hooks.publisher(publisher)
	}
	listing := newRelayListing(publisher, id, password)
	if !cfg.isolated {
		if err := listing.publish(); err != nil {
			return err
		}
	}
	stopListing, err := id.Roster.Watch(listing.poke)
	if err != nil {
		return err
	}
	defer stopListing()
	if !cfg.isolated {
		go listing.run(ctx, func(err error) { cfg.Log.Error("publishing discovery failed", "err", err) })
	}
	application.ShareTokens = network
	application.Admission = settings
	if err := application.RefreshAdmission(ctx); err != nil {
		return err
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := application.RefreshAdmission(ctx); err != nil && ctx.Err() == nil {
					cfg.Log.Error("publishing admission status failed")
				}
			}
		}
	}()
	application.Password = passwordControl{password, listing.poke}
	if cfg.hooks != nil && cfg.hooks.password != nil {
		cfg.hooks.password(application.Password, password)
	}
	if err := application.SetPasswordInfo(ctx, password.enabled()); err != nil {
		return err
	}
	application.ShareNetwork = shareNetwork{id}
	relays.states = network.RelayStatus
	if err := watchConnections(ctx, network, func(list []app.ConnectionInfo) {
		// A Node shutting down has no one left to tell.
		if err := application.SetConnections(ctx, list); err != nil && ctx.Err() == nil {
			cfg.Log.Error("publishing connections failed", "err", err)
		}
	}); err != nil {
		return err
	}
	application.Relays = relays
	if err := lock.verify(); err != nil {
		return err
	}
	hostDir := filepath.Join(cfg.Dir, "exit")
	if err := os.MkdirAll(filepath.Join(hostDir, "keys"), 0o700); err != nil {
		return err
	}
	for _, dir := range []string{hostDir, filepath.Join(hostDir, "keys")} {
		if err := secureControlDir(dir); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(hostDir, "providers.json")); errors.Is(err, os.ErrNotExist) {
		if err := writeFile(filepath.Join(hostDir, "providers.json"), []byte("[]")); err != nil {
			return err
		}
	}
	nodes.mu.Lock()
	nodes.net = network
	nodes.mu.Unlock()
	host := &hostedExit{env: cfg.ExitEnv, dir: hostDir, exe: exe, verifyDir: lock.verify, relays: relays.URLs, restart: make(chan struct{}, 1), relaysMoved: make(chan struct{}, 1), providers: application.ExitProviders, policy: application.ExitPolicy, name: nodes.SelfName, hideErrors: application.ExitHidesEngineErrors, log: cfg.Log}
	relays.changed = func(urls []string) {
		endpoints.setRelays(urls)
		network.NetworkChanged()
		host.relaysChanged()
	}
	application.ExitHost = host
	if err := application.StartExitHost(ctx); err != nil {
		return err
	}
	defer func() { _ = host.SetEnabled(context.Background(), false) }()
	syncOwners := func() {
		if !selfStillOwner(id.Roster, id.Signer.Public()) {
			cfg.Log.Warn("this Node was removed from the Network; stopping")
			cancel()
			return
		}
		nodes.pruneClients()
		if err := application.PruneRemovedNodes(ctx, ownerPresent(id.Roster)); err != nil && ctx.Err() == nil {
			cfg.Log.Error("pruning removed nodes failed", "err", err)
		}
	}
	syncOwners()
	if cfg.hooks != nil && cfg.hooks.nodesReady != nil {
		cfg.hooks.nodesReady(nodes)
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	// lan is made below, once the main listener is: names reads it then.
	var lan *lanManager
	names := func() []string {
		if lan == nil {
			return nil
		}
		return lanNames(lan.Info().URLs)
	}
	mux := http.NewServeMux()
	localMayKnock := func(r *http.Request) bool {
		return knockingOrigin(r, publisher.Pages) || (pairingOverHTTPS(r) && hub.admission.hasHTTP())
	}
	mux.Handle("/ws", pairingWebSocket(network, localMayKnock, trustedPairing))
	seen := newLANSeen(ctx, id.Keypair.Public)
	if cfg.isolated {
		seen.deafen()
	}
	mux.Handle("/discovery", localDiscovery(id, password, seen, publisher.Pages))
	mux.Handle("/vandra", nodeProbe(id, password, nil, trustedPairing, settings))
	registerAdmissionHTTP(mux, id, hub.admission)
	apiHandler := apiFromPages(application.APIHandler(), names, trustedPairing)
	mux.Handle("/api/", apiHandler)
	mux.Handle("/mcp", apiHandler)
	web := webui.Handler(cfg.Web)
	mux.HandleFunc("GET /join-node", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		r = r.Clone(r.Context())
		r.URL.Path = "/"
		r.URL.RawPath = ""
		web.ServeHTTP(w, r)
	})
	mux.Handle("/", web)
	// Waiting pairings end with the Node rather than with Shutdown's timeout.
	base := func(net.Listener) context.Context { return ctx }
	httpSrv := &http.Server{ErrorLog: bridge.PrivateHTTPLog, Handler: mux, ReadHeaderTimeout: readHeaderTimeout, BaseContext: base}
	publishHTTPS := publishAsync(ctx, func(info app.HTTPSInfo) {
		if err := application.SetHTTPSInfo(ctx, info); err != nil && ctx.Err() == nil {
			cfg.Log.Error("publishing HTTPS failed", "err", err)
		}
	})
	https := newHTTPSManager(ctx, cfg.Dir, mux, cfg.Log, func(info app.HTTPSInfo) {
		endpoints.setHTTPS(info)
		publishHTTPS(info)
		if cfg.hooks != nil && cfg.hooks.https != nil {
			cfg.hooks.https(info)
		}
	})
	application.HTTPS = https
	defer https.Close()
	if err := https.start(cfg.HTTPS); err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	// Devices on the local network may knock to pair without an invite.
	mayKnock := func(r *http.Request) bool { return lanMayKnock(r, publisher.Pages, names) }
	lanMux := http.NewServeMux()
	lanMux.Handle("/ws", pairingWebSocket(network, mayKnock, trustedPairing))
	lanMux.Handle("/vandra", nodeProbe(id, password, mayKnock, trustedPairing, settings))
	// The API answers here only while the owner lets it, checked on each
	// request, so turning it off refuses the next at once.
	lanAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lan.LANAPI() {
			apiHandler.ServeHTTP(w, r)
			return
		}
		plainAPIRefused.ServeHTTP(w, r)
	})
	lanMux.Handle("/api/", lanAPI)
	lanMux.Handle("/mcp", lanAPI)
	lanMux.Handle("/", mux)
	adv := &advertiser{
		name: id.publishedName, network: id.Network, key: id.Keypair.Public, log: cfg.Log,
		networkName: func() string { name, _ := id.Roster.NetworkName(); return name },
	}
	defer adv.close()
	publishLAN := publishAsync(ctx, func(info app.LANInfo) {
		if err := application.SetLANInfo(ctx, info); err != nil && ctx.Err() == nil {
			cfg.Log.Error("publishing LAN failed", "err", err)
		}
	})
	lan = newLANManager(ctx, cfg.Dir, port, lanMux, cfg.Log, func(info app.LANInfo) {
		adv.update(info)
		endpoints.setLAN(info)
		publishLAN(info)
		if cfg.hooks != nil && cfg.hooks.lan != nil {
			cfg.hooks.lan(info)
		}
	})
	lan.networkChanged = network.NetworkChanged
	application.LAN = lan
	application.RenameNode = func(name string) error {
		if err := endpoints.renameAndAdvertise(name, lan); err != nil {
			return err
		}
		host.mu.Lock()
		enabled := host.cancel != nil
		host.mu.Unlock()
		if enabled {
			if err := host.syncPolicy(ctx); err != nil {
				cfg.Log.Warn("refreshing Exit name failed", "err", err)
			}
		}
		return nil
	}
	defer lan.Close()
	if cfg.hooks != nil && cfg.hooks.lanSetup != nil {
		cfg.hooks.lanSetup(lan)
	}
	lan.byDefault, lan.apiFixed = cfg.LANByDefault, cfg.LANAPI
	if err := lan.start(cfg.LAN); err != nil {
		return err
	}
	bases := func() []string {
		// A broken endpoints file leaves them out; publishing reports it.
		endpoints, _ := Endpoints(cfg.Dir)
		return inviteBases(ln.Addr(), https.Info().URL, endpoints, lan.Info().URLs)
	}

	openPairing := func(local bool) ([]string, string, time.Time, error) {
		inv, expires, err := hub.open(inviteTTL)
		if err != nil {
			return nil, "", time.Time{}, err
		}
		reach := ""
		pages := publisher.Pages()
		if len(pages) > 0 {
			if reach, err = listing.reach(inviteTTL); err != nil {
				return nil, "", time.Time{}, err
			}
		}
		return pairingLinks(bases(), id, inv, "", local, network.RelayStatus(), pages...), reach, expires, nil
	}
	manager := &appDevices{devs: devs, pairings: waiting, invite: func() ([]string, string, time.Time, error) {
		return openPairing(false)
	}, handoff: func(session string) (string, []string, time.Time, error) {
		inv, handoffID, expires, err := hub.openHandoff()
		if err != nil {
			return "", nil, time.Time{}, err
		}
		return handoffID, pairingLinks(bases(), id, inv, session, false, network.RelayStatus(), publisher.Pages()...), expires, nil
	}}
	application.Devices = manager
	var updates *updateManager
	if cfg.Updates != nil {
		updates = newUpdateManager(ctx, cfg.Dir, cfg.Built, *cfg.Updates, cfg.Log, publishAsync(ctx, func(info app.UpdateInfo) {
			if err := application.SetUpdateInfo(ctx, info); err != nil && ctx.Err() == nil {
				cfg.Log.Error("publishing update failed", "err", err)
			}
		}))
		updates.audit = func(version string) error { return application.AuditRequiredUpdate(ctx, version) }
		updates.reserve = func(rctx context.Context) (func(), error) { return application.ReserveUpdate(rctx) }
		if exits, ok := application.ExitHost.(*hostedExit); ok {
			updates.drain = exits.Drain
		}
		updates.pauseTurns = application.PauseTurns
		application.Updates = updates
		defer updates.Close()
	}
	if cfg.hooks != nil && cfg.hooks.ready != nil {
		cfg.hooks.ready(manager)
	}
	if cfg.hooks != nil && cfg.hooks.httpsReady != nil {
		cfg.hooks.httpsReady(https)
	}
	if cfg.hooks != nil && cfg.hooks.lanReady != nil {
		cfg.hooks.lanReady(lan)
	}
	if cfg.hooks != nil && cfg.hooks.serving != nil {
		cfg.hooks.serving(ln.Addr())
	}
	printOut("Vandra is serving on %s\nPair a browser within %v by opening:\n  %s\n",
		servingAddresses(bases()), inviteTTL, pairingLinks(bases(), id, startupInvite, "", true, nil)[0])

	var wg sync.WaitGroup
	wg.Go(func() { endpoints.run(ctx) })
	wg.Go(func() { devs.watchRoster(ctx, endpoints.notify, syncOwners) })
	wg.Go(func() {
		devs.renewal.Run(ctx, devs.memberConnected, func(err error) {
			cfg.Log.Error("renewing connected members failed", "err", err)
		})
	})
	if updates != nil {
		wg.Go(updates.run)
	}

	cli := newCLIDevice(cfg.Dir, devs)
	runner := cfg.Runner
	if runner == "" {
		runner = RunnerManual
	}
	version := cfg.Version
	if version == "" && cfg.Updates != nil {
		version = cfg.Updates.Version
	}
	health := func() HealthInfo {
		return HealthInfo{
			Status:  "ok",
			Runner:  runner,
			Service: cfg.Service,
			PID:     os.Getpid(),
			Version: version,
			Built:   cfg.Built,
			Dir:     resolved(cfg.Dir),
			Listen:  ln.Addr().String(),
			Node:    id.Keypair.Public.String(),
			Network: hex.EncodeToString(id.Network[:]),
		}
	}
	activity := func(reqCtx context.Context) ActivityInfo {
		work := application.ActiveWork(reqCtx)
		info := ActivityInfo{
			Known:           work.Known,
			Turns:           work.Turns,
			Background:      work.Background,
			AgentOperations: work.AgentOperations,
			Terminals:       work.Terminals,
			Updating:        work.Updating,
			UnknownReasons:  work.UnknownReasons,
		}
		if updates != nil && updates.isWorking() {
			info.Updating = true
		}
		if exits, ok := application.ExitHost.(*hostedExit); ok {
			runs, err := exits.ActiveRuns(reqCtx)
			if err != nil {
				info.Known = false
				info.UnknownReasons = append(info.UnknownReasons, "could not inspect hosted Exit runs")
			} else {
				info.ExitRuns = runs
			}
		}
		return info
	}
	errs := make(chan error, 4)
	wg.Go(func() {
		serveControlWithProbes(ctx, control, func() string {
			links, reach, _, _ := openPairing(true)
			if reach != "" {
				links = append(links, "code:"+reach)
			}
			return strings.Join(links, " ")
		}, func() (string, error) {
			return devs.appKey(id, bases()[0], cfg.Log)
		}, devs, waiting, &nodeOwners{application: application, roster: id.Roster, networkID: id.Network, signer: id.Signer, network: network}, cfg.Log, endpoints.notify, application.Control,
			&localAPI{call: func(ctx context.Context, name string, request []byte) ([]byte, error) {
				key, err := cli.key()
				if err != nil {
					return nil, err
				}
				answer, err := application.CallAsDevice(ctx, key, name, request)
				cfg.Log.Info("control socket call", "method", name, "device", key.String()[:12], "ok", err == nil)
				return answer, err
			}, stream: func(ctx context.Context, name string, request []byte, ch state.Channel) error {
				key, err := cli.key()
				if err != nil {
					return err
				}
				return application.StreamAsDevice(ctx, key, name, request, ch)
			}, upload: func(ctx context.Context, size uint64, digest [32]byte, r io.Reader) (string, error) {
				key, err := cli.key()
				if err != nil {
					return "", err
				}
				blob, err := application.UploadAsDevice(ctx, key, size, digest, r)
				cfg.Log.Info("control socket upload", "device", key.String()[:12], "bytes", size, "ok", err == nil)
				return blob, err
			}}, health, activity)
	})
	if cfg.OnReady != nil {
		cfg.OnReady()
	}
	wg.Go(func() {
		if err := httpSrv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			errs <- err
		}
	})
	// Connections are served by the Network's extensions: the State serves
	// members, Nodes and guests, and presence watches member connections.
	wg.Go(func() {
		if err := application.Run(ctx); !errors.Is(err, context.Canceled) {
			errs <- err
		}
	})
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdown)
	https.Close()
	lan.Close()
	_ = network.Close()
	_ = control.Close()
	wg.Wait()
	return err
}

// UploadsDir is where the Node in dir keeps the files sent with messages,
// which agents read from there.
func UploadsDir(dir string) string { return filepath.Join(dir, "uploads") }

// HoldsDir is where the Node in dir finds the agents it left running,
// held for it while it restarts.
func HoldsDir(dir string) string { return filepath.Join(dir, "holds") }

// resolved is path with the links in its longest existing part resolved,
// the rest as it is; path if nothing of it resolves.
func resolved(path string) string {
	rest := ""
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(dir) == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// openStateDB opens the main database in dir. The path is escaped: SQLite
// decodes it as a URI, and would otherwise open another directory's file
// when dir has a percent sign. sqlitestore needs WAL mode and
// synchronous=FULL on every connection.
func openStateDB(dir string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+url.PathEscape(filepath.Join(dir, "node.db"))+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)")
}
