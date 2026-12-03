package oidc

import (
	"context"
	"fmt"
	"github.com/Bowl42/vandra/internal/admission"
	"log/slog"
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
	base := []string{"VANDRA_OIDC_ORIGIN=https://node.example.test", "VANDRA_OIDC_PROVIDERS_WORK_ISSUER=https://id.example.test", "VANDRA_OIDC_PROVIDERS_WORK_CLIENT_ID=web", "VANDRA_OIDC_PROVIDERS_WORK_CLIENT_SECRET=synthetic", "VANDRA_OIDC_PROVIDERS_WORK_SUBJECTS=member"}
	log := slog.New(slog.DiscardHandler)
	if oidcFromEnv(base, log) == nil {
		t.Fatal("valid configuration rejected")
	}
	for _, extra := range []string{
		"VANDRA_OIDC_ORIGIN=http://node.example.test", "VANDRA_OIDC_CLIENT_ORIGINS=https://web.example.test/path", "VANDRA_OIDC_PROVIDERS_WORK_SUBJECTS=*", "VANDRA_OIDC_PROVIDERS_WORK_CLIENT_SECRET=", "VANDRA_OIDC_PROVIDERS_WORK_UNKNOWN=value", "VANDRA_OIDC_PROVIDERS_BAD_KEY=value", "VANDRA_OIDC_PROVIDERS_OTHER_ISSUER=https://id.example.test",
	} {
		if oidcFromEnv(append(append([]string{}, base...), extra), log) != nil {
			t.Fatalf("accepted invalid configuration: %s", strings.Split(extra, "=")[0])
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
	v := admission.Verification{Origin: origin, Evidence: []byte("synthetic")}
	a.save("synthetic", oidcFlow{client: origin, subject: "work:member", expires: time.Now().Add(-time.Second)})
	if a.verify(v).Allow {
		t.Fatal("expired evidence accepted")
	}
	a.save("synthetic", oidcFlow{client: origin, subject: "work:member", expires: time.Now().Add(time.Minute)})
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
