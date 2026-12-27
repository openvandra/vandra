// Command nsh runs an isolated Node with only the fake agent plugin.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"golang.org/x/crypto/scrypt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/node"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "plugin" {
		err := agentplugin.Serve(func(_ context.Context, init agentplugin.Init) (app.Agent, error) {
			if err := os.MkdirAll(init.Dir, 0700); err != nil {
				return nil, err
			}
			delay := 20 * time.Millisecond
			if value := os.Getenv("VANDRA_NSH_FIXTURE_DELAY"); value != "" {
				parsed, err := time.ParseDuration(value)
				if err != nil || parsed < 0 || parsed > time.Second {
					return nil, errors.New("invalid fixture delay")
				}
				delay = parsed
			}
			return &fixtureAgent{Agent: fakeagent.Agent{Dir: init.Dir, Delay: delay}}, nil
		}, os.Stdin, os.Stdout)
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	dir := flag.String("dir", "", "throwaway state directory")
	relayMode := flag.Bool("relay", false, "pair through a throwaway relay")
	output := flag.String("output", "", "private fixture configuration file")
	recoveryFixture := flag.Bool("recovery-fixture", false, "inject a synthetic failure before plugin dispatch")
	voiceFixture := flag.Bool("voice-fixture", false, "serve a synthetic speech recognition engine")
	providerFixture := flag.Bool("provider-fixture", false, "serve a synthetic provider model list")
	manualPairing := flag.Bool("manual-pairing", false, "approve only the fixture owner automatically")
	passwordOnly := flag.Bool("password-only", false, "require the synthetic password instead of approving knocks")
	browserFixture := flag.Bool("browser-fixture", false, "serve a loopback page for browser captures")
	secondNode := flag.Bool("second-node", false, "admit a second Node, which never runs, to the Network")
	relayURL := flag.String("relay-url", "", "use the relay another fixture serves, so two Nodes find each other")
	web := flag.String("web", "", "built web client for side-by-side fixture inspection")
	flag.Parse()
	if *dir == "" || *output == "" {
		log.Fatal("dir and output are required")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	plugin, err := agentplugin.Start(ctx, "fake", []string{executable, "plugin"}, agentplugin.Init{Dir: filepath.Join(*dir, "transcripts")})
	if err != nil {
		log.Fatal(err)
	}
	defer plugin.Close()
	project := filepath.Join(*dir, "synthetic-project")
	if err := os.MkdirAll(project, 0700); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "synthetic.txt"), []byte("Synthetic attachment bytes."), 0600); err != nil {
		log.Fatal(err)
	}
	if *passwordOnly {
		// Seed only this disposable Node with the synthetic password hash.
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			log.Fatal(err)
		}
		hash, err := scrypt.Key([]byte("synthetic-password"), salt, 1<<15, 8, 1, 32)
		if err != nil {
			log.Fatal(err)
		}
		data, err := json.Marshal(map[string][]byte{"salt": salt, "hash": hash})
		if err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(*dir, "password.json"), data, 0600); err != nil {
			log.Fatal(err)
		}
	}
	out := &fixtureOutput{file: *output, project: project, codes: make(chan string, 4), relayed: *relayMode}
	if *browserFixture {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Synthetic workspace</title><style>body{font:16px system-ui;margin:32px;color:#222;background:#fff}article{max-width:640px}input,button{font:inherit;padding:8px;border:1px solid #888;border-radius:6px}section{padding:24px;border:1px solid #ddd;border-radius:12px;margin:24px 0}</style></head><body><article><h1>Synthetic workspace</h1><p>A local page for comparing remote browser controls.</p><section><h2>Release checklist</h2><ul><li>Review the proposed change</li><li>Run synthetic checks</li><li>Share the result</li></ul></section><label>Note <input placeholder="A synthetic note"></label><button>Save note</button></article></body></html>`)
		}))
		defer server.Close()
		out.browser = server.URL
	}
	if *voiceFixture {
		server := voiceServer()
		defer server.Close()
		out.voice = "ws" + strings.TrimPrefix(server.URL, "http")
	}
	if *providerFixture {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || (r.URL.Path != "/models" && r.URL.Path != "/v1/models") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"synthetic-model","object":"model","owned_by":"synthetic"}]}`)
		}))
		defer server.Close()
		out.provider = server.URL + "/v1"
	}
	go func() {
		approved := false
		for {
			select {
			case <-ctx.Done():
				return
			case code := <-out.codes:
				if *passwordOnly || (*manualPairing && approved) {
					continue
				}
				if _, err := node.Ask(*dir, "pairing allow "+code); err != nil {
					log.Print(err)
				} else {
					approved = true
				}
			}
		}
	}()
	relays := []string{}
	if *relayURL != "" {
		relays = append(relays, *relayURL)
	}
	if *relayMode {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
		page := "http://" + listener.Addr().String()
		directory, err := discovery.New(discovery.Options{Domain: app.Domain, Page: page})
		if err != nil {
			log.Fatal(err)
		}
		relay, err := keywire.NewRelay(keywire.RelayConfig{Domain: app.Domain, Services: map[byte]keywire.RelayService{keywire.DiscoveryService: directory}, ClientAddr: directory.ClientAddr})
		if err != nil {
			log.Fatal(err)
		}
		defer func() { _ = relay.Close() }()
		mux := http.NewServeMux()
		mux.Handle("/reach", directory.Handler())
		mux.Handle("/nearby", directory.Handler())
		mux.Handle("/", relay)
		server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		defer func() { _ = server.Close() }()
		go func() { _ = server.Serve(listener) }()
		relays = append(relays, "ws://"+listener.Addr().String()+"/")
	}
	if *relayMode {
		go func() {
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for attempt := 0; attempt < 30; attempt++ {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				if response, err := node.Ask(*dir, "pair"); err == nil {
					if _, err := out.Write([]byte(response)); err != nil {
						log.Print(err)
					}
					if _, err := os.Stat(*output); err == nil {
						return
					}
				}
			}
		}()
	}
	if *secondNode {
		// Its link is spent on the second Node: the client is told of the next.
		ready := *out
		out.file = filepath.Join(*dir, "first.json")
		go func() {
			if err := admitSecondNode(ctx, *dir, out.file, &ready); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}()
	}
	var offered app.Agent = plugin
	if *recoveryFixture {
		offered = recoveryAgent{Plugin: plugin}
	}
	err = node.Run(ctx, node.Config{Dir: *dir, Scratch: filepath.Join(*dir, "scratch"), Listen: "127.0.0.1:0", NetworkName: "Synthetic native test", Web: os.DirFS(*web), Relays: &relays, Agents: []app.Offered{{ID: "fake", Name: "Fake agent", Agent: offered}}, Out: out, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

// admitSecondNode joins fresh Node keys to the running Node's Network once the
// file started is there, and then writes a link that is not used to ready.
func admitSecondNode(ctx context.Context, dir, started string, ready io.Writer) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	response, err := node.Ask(dir, "pair")
	if err != nil {
		return err
	}
	for _, field := range strings.Fields(response) {
		if strings.HasPrefix(field, "http://127.0.0.1:") && strings.Contains(field, "#/networks/") {
			if err := node.Join(ctx, node.JoinConfig{Dir: dir + "-second", Name: "Second Node"}, field); err != nil {
				return err
			}
			if response, err = node.Ask(dir, "pair"); err != nil {
				return err
			}
			_, err = io.WriteString(ready, response)
			return err
		}
	}
	return errors.New("the Node offered no pairing link")
}

type fixtureOutput struct {
	file     string
	project  string
	codes    chan string
	relayed  bool
	voice    string
	provider string
	browser  string
}

func (f *fixtureOutput) Write(data []byte) (int, error) {
	if len(data) > 8192 {
		return 0, errors.New("fixture output too large")
	}
	text := string(data)
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "http://127.0.0.1:") && strings.Contains(field, "#/networks/") {
			invite, _, parseErr := app.ParseInviteLink(field)
			if parseErr != nil || (f.relayed && invite.Via == "") {
				continue
			}
			b, err := json.Marshal(map[string]string{"invite": field, "project": f.project, "relay": invite.Via, "provider": f.provider, "voice": f.voice, "browser": f.browser})
			if err != nil {
				return 0, err
			}
			if err := os.WriteFile(f.file, b, 0600); err != nil {
				return 0, err
			}
		}
	}
	if _, after, ok := strings.Cut(text, ". Code: "); ok {
		code, _, _ := strings.Cut(after, ". ")
		select {
		case f.codes <- code:
		default:
			return 0, errors.New("too many fixture pairings")
		}
	}
	return len(data), nil
}
