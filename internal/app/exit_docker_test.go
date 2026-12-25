//go:build bridgedocker

package app_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestExitModels(t *testing.T) {
	addr := os.Getenv("EXIT_MODELS")
	if addr == "" {
		t.Skip("not fake models")
	}
	bases := map[string]string{"own": fakemodel.NewAnthropic(t, anthropicAs("own", "")).URL(), "codex": fakemodel.NewResponses(t, codexAs("codex")).URL()}
	mux := http.NewServeMux()
	for name, base := range bases {
		target, _ := url.Parse(base)
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1
		mux.Handle("/"+name+"/", http.StripPrefix("/"+name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
			if err != nil {
				t.Error(err)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte("HOST_ONLY_STANDALONE_CONFIG")) {
				t.Error("host configuration reached model")
				http.Error(w, "host configuration leaked", 500)
				return
			}
			if bytes.Contains(b, []byte("wait for revoke")) {
				if err := os.WriteFile("/io/slow-started", []byte("started"), 0o600); err != nil {
					t.Error(err)
				}
				select {
				case <-r.Context().Done():
				case <-time.After(90 * time.Second):
				}
				return
			}
			proxy.ServeHTTP(w, r)
		})))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	fmt.Println("exit: models ready")
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		t.Fatal(err)
	}
}

func exitOfferFile(t *testing.T) *apppb.AddExit {
	t.Helper()
	b, err := os.ReadFile("/io/offer")
	if err != nil {
		t.Fatal(err)
	}
	b, err = base64.RawURLEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(string(b)), "vandra-exit:"))
	if err != nil {
		t.Fatal(err)
	}
	offer := &apppb.AddExit{}
	if err = proto.Unmarshal(b, offer); err != nil {
		t.Fatal(err)
	}
	return offer
}

func TestExitDevice(t *testing.T) {
	action := os.Getenv("EXIT_DO")
	if action == "" {
		t.Skip("not Exit device")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	n, roster := openDevice(t, os.Getenv("BRIDGE_STATE"))
	defer n.Close()
	cl, err := dialNode(ctx, n, roster, os.Getenv("BRIDGE_TO"), os.Getenv("BRIDGE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if action == "offer" {
		request, _ := proto.Marshal(&apppb.CreateExitOffer{Label: "hosted-caller", Entries: []*apppb.ExitEntry{{Agent: "claude"}, {Agent: "codex"}}, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()})
		code, err := cl.CommandResult(ctx, [16]byte(uri.NewID()), "exit.offer", request)
		if err != nil {
			t.Fatal(err)
		}
		var offer apppb.ExitOfferCode
		if err := proto.Unmarshal(code, &offer); err != nil {
			t.Fatal(err)
		}
		code = []byte(offer.GetCode())
		if err := os.WriteFile("/io/offer", code, 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Println("exit: Node hosted offer ready")
		return
	}
	if action == "refuse" {
		o := exitOfferFile(t)
		h := o.Offer
		kp, _ := keywire.GenerateKeypair()
		at := strings.TrimRight(strings.Replace(h.Endpoints[0], "http://", "ws://", 1), "/") + "/ws"
		c, err := keywire.DialAnonymous(ctx, "vandra", at, keywire.NetworkID(h.Network), keywire.Key(h.HostKey), kp, nil, app.Domain)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		guest, err := state.NewClient(c, state.ClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = guest.Query(ctx, "bridge.engines", nil); err == nil {
			t.Fatal("ungranted caller listed engines")
		}
		if _, err = c.AcceptInvite(ctx, h.Invite, ed25519.PrivateKey(o.InvitePrivate), nil, nil); err == nil {
			t.Fatal("B redeemed A's spent offer")
		}
		fmt.Println("exit: refused ungranted Network B")
		return
	}
	if action == "redeem" {
		// An optional manual exception remains separate from the lender code.
		invitation := exitOfferFile(t)
		request := &apppb.RedeemExit{Invitation: invitation}
		if address := os.Getenv("EXIT_DIAL_ADDRESS"); address != "" {
			request.DialAddresses = []string{address}
		}
		b, _ := proto.Marshal(request)
		if err = cl.Command(ctx, [16]byte(uri.NewID()), "exit.add", b); err != nil {
			t.Fatal(err)
		}
		sub, err := cl.Subscribe(ctx, "exits", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		var host *apppb.Exit
		for host == nil {
			batch, err := sub.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range batch.Rows {
				e := &apppb.Exit{}
				if !row.Deleted && proto.Unmarshal(row.Data, e) == nil && bytes.Equal(e.GetHost().GetHostKey(), invitation.Offer.HostKey) && !e.Removed {
					host = e
				}
			}
		}
		// One of the Network's Nodes lists the Exit for all.
		listings, err := cl.Subscribe(ctx, "exit-engines", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer listings.Close()
		var engines *apppb.Engines
		for engines == nil {
			batch, err := listings.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range batch.Rows {
				rec := &apppb.ExitEngines{}
				if !row.Deleted && proto.Unmarshal(row.Data, rec) == nil && rec.ExitId == host.Id && rec.Engines != nil {
					engines = rec.Engines
				}
			}
		}
		for _, p := range host.Providers {
			model := ""
			for _, e := range engines.Engines {
				if e.Agent == p.Agent {
					if p.Provider == "" && len(e.Models) > 0 {
						for _, offered := range e.Models {
							if offered.Id != "" {
								model = offered.Id
								break
							}
						}
					}
					for _, provider := range e.Providers {
						if provider.Id == p.Provider && len(provider.Models) > 0 {
							model = provider.Models[0]
						}
					}
				}
			}
			fmt.Printf("exit: provider %s %s %s\n", p.Agent, p.Id, model)
		}
		return
	}
	if action == "status" {
		b, err := cl.Query(ctx, "exit.status", nil)
		if err != nil {
			t.Fatal(err)
		}
		out := &apppb.ExitStatuses{}
		if err = proto.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		if len(out.Exits) != 1 || out.Exits[0].Turns == 0 || out.Exits[0].InputTokens+out.Exits[0].OutputTokens <= 0 {
			t.Fatalf("caller usage missing: %v", out)
		}
		fmt.Printf("exit: caller usage %d %d %d %s\n", out.Exits[0].Turns, out.Exits[0].InputTokens, out.Exits[0].OutputTokens, out.Exits[0].Reachability)
		return
	}
	if action != "session" && action != "revoked-session" && action != "failed-session" && action != "unsupported-effort" {
		t.Fatal("unknown Exit device action")
	}
	command := func(name string, m proto.Message) {
		b, _ := proto.Marshal(m)
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			t.Fatal(err)
		}
		if err := cl.Command(ctx, id, name, b); err != nil {
			t.Fatal(err)
		}
	}
	agent := cmp.Or(os.Getenv("EXIT_AGENT"), "codex")
	permission := "full"
	if agent == "claude" {
		permission = "bypassPermissions"
	}
	sid := uri.NewID().String()
	create := &apppb.CreateSession{Id: sid, Title: "Synthetic Exit turn", Agent: agent, Provider: os.Getenv("EXIT_PROVIDER"), Model: os.Getenv("EXIT_MODEL"), Effort: os.Getenv("EXIT_EFFORT"), Permission: permission, Cwd: "/tmp/caller-work"}
	if action == "unsupported-effort" {
		create.Effort = "medium"
		b, _ := proto.Marshal(create)
		var id [16]byte
		_, _ = rand.Read(id[:])
		err := cl.Command(ctx, id, "session.create", b)
		if err == nil || !strings.Contains(err.Error(), "has no effort medium") {
			t.Fatalf("unadvertised effort: %v", err)
		}
		fmt.Println("exit: refused unadvertised effort")
		return
	}
	minTurns := int64(1)
	if prior := os.Getenv("EXIT_RESUME"); prior != "" {
		data, err := os.ReadFile("/io/resume-id")
		if err != nil {
			t.Fatal(err)
		}
		sid = string(data)
		if prior == "sealed" {
			minTurns = 2
		} else {
			minTurns = 3
		}
	} else {
		command("session.create", create)
		if os.Getenv("EXIT_SAVE") != "" {
			if err := os.WriteFile("/io/resume-id", []byte(sid), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	prompt := borrowPrompt(os.Getenv("EXIT_MODEL"))
	if mark := os.Getenv("EXIT_MARK"); mark != "" {
		prompt += " " + mark
	}
	if os.Getenv("EXIT_EFFORT") != "" {
		prompt += " [borrow-effort:" + os.Getenv("EXIT_EFFORT") + "]"
	}
	if action == "failed-session" {
		prompt = "fail borrow"
	}
	if action == "revoked-session" {
		prompt = "wait for revoke"
	}
	command("session.send", &apppb.SendMessage{SessionId: sid, Text: prompt})
	read, _ := proto.Marshal(&apppb.ReadSession{Id: sid, Limit: 200})
	sub, err := cl.Subscribe(ctx, "sessions", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for {
		batch, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range batch.Rows {
			session := &apppb.Session{}
			if row.Deleted || proto.Unmarshal(row.Data, session) != nil || session.Id != sid || int64(session.Turns) < minTurns || session.State != apppb.SessionState_SESSION_STATE_IDLE {
				continue
			}
			if action == "failed-session" {
				if session.LastTurn == nil || session.LastTurn.Status != apppb.TurnStatus_TURN_STATUS_FAILED ||
					!strings.Contains(session.LastTurn.Error, "the Exit engine could not sign in") || strings.Contains(session.LastTurn.Error, "synthetic lender rejection") {
					t.Fatal("expected a redacted lender failure")
				}
				fmt.Println("exit: borrower received redacted failure")
				return
			}
			if action == "revoked-session" {
				if session.LastTurn == nil || session.LastTurn.Status == apppb.TurnStatus_TURN_STATUS_COMPLETED {
					t.Fatalf("revoked turn completed: %v", session.LastTurn)
				}
				fmt.Println("exit: revoked turn ended")
				return
			}
			b, err := cl.Query(ctx, "session.read", read)
			if err != nil {
				t.Fatal(err)
			}
			transcript := &apppb.SessionRead{}
			if err = proto.Unmarshal(b, transcript); err != nil {
				t.Fatal(err)
			}
			text := ""
			for _, turn := range transcript.Turns {
				text += turn.Text + "\n"
			}
			want := os.Getenv("EXIT_EXPECT")
			if !strings.Contains(text, want) {
				t.Fatalf("caller session answer lacks %q (%v): %s", want, session.LastTurn, text)
			}
			if err = os.WriteFile(filepath.Join("/io", "caller-answer"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			fmt.Println("exit: session answered", want)
			return
		}
	}
}
