package oidc

import (
	"context"
	"fmt"
	"github.com/openvandra/vandra/internal/admission"
	"golang.org/x/oauth2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReceiptAndReplayCapacityAndExpiry(t *testing.T) {
	a := &oidcPairing{flows: map[string]oidcFlow{}, consumed: map[string]time.Time{}}
	expires := time.Now().Add(time.Minute)
	for i := 0; i < maxOIDCFlows; i++ {
		if !a.save(fmt.Sprint(i), oidcFlow{expires: expires}) || !a.consume(fmt.Sprint(i), expires) {
			t.Fatal("capacity unavailable")
		}
	}
	if a.save("overflow", oidcFlow{expires: expires}) || a.consume("overflow", expires) {
		t.Fatal("capacity exceeded")
	}
	a.flows["0"] = oidcFlow{expires: time.Now().Add(-time.Second)}
	a.consumed["0"] = time.Now().Add(-time.Second)
	if _, ok := a.take("0", func(oidcFlow) bool { return true }); ok {
		t.Fatal("expired receipt accepted")
	}
	if a.wasConsumed("0") {
		t.Fatal("expired replay id retained")
	}
	if !a.save("replacement", oidcFlow{expires: expires}) || !a.consume("replacement", expires) {
		t.Fatal("expired slots not reclaimed")
	}
	if a.consume("replacement", expires) {
		t.Fatal("state consumed twice")
	}
}

func TestConfigurationFailsClosed(t *testing.T) {
	base := settings{Origin: "https://node.example.test", Providers: []providerSettings{{ID: "work", Issuer: "https://id.example.test", ClientID: "web", Subjects: "member"}}}
	if _, err := configured(base, map[string]string{"work": "synthetic"}); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*settings){
		func(s *settings) { s.Origin = "http://node.example.test" },
		func(s *settings) { s.Clients = "https://web.example.test/path" },
		func(s *settings) { s.Providers[0].Subjects = "*" },
		func(s *settings) { s.Providers[0].ID = "bad_key" },
	} {
		s := base
		s.Providers = append([]providerSettings(nil), base.Providers...)
		mutate(&s)
		if _, err := configured(s, map[string]string{"work": "synthetic"}); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestProviderDiscoveryBoundsAndCancellation(t *testing.T) {
	for _, mode := range []string{"oversized", "cancelled", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "oversized" {
					_, _ = w.Write([]byte(strings.Repeat("x", (1<<20)+1)))
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			client := *server.Client()
			client.Transport = oidcTransport{client.Transport}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			p := &oidcProvider{issuer: server.URL, clientID: "web"}
			if _, err := p.connect(ctx, &client, "https://node.example.test/auth/oidc/work/callback"); err == nil {
				t.Fatal("accepted provider failure")
			}
			if p.ready.Load() != nil {
				t.Fatal("failed discovery cached")
			}
		})
	}
}

func TestEvidenceExpiryAndConcurrentConsumption(t *testing.T) {
	a := &oidcPairing{flows: map[string]oidcFlow{}}
	origin := "https://web.example.test"
	token := oauth2.GenerateVerifier()
	v := admission.Verification{Origin: origin, Evidence: []byte(token)}
	a.save(token, oidcFlow{client: origin, subject: "work:member", expires: time.Now().Add(-time.Second)})
	if a.verify(v).Allow {
		t.Fatal("expired evidence accepted")
	}
	a.save(token, oidcFlow{client: origin, subject: "work:member", expires: time.Now().Add(time.Minute)})
	var admitted atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if a.verify(v).Allow {
				admitted.Add(1)
			}
		})
	}
	group.Wait()
	if admitted.Load() != 1 {
		t.Fatalf("single-use evidence admitted %d knocks", admitted.Load())
	}
}
