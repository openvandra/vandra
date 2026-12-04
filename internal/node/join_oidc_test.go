package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestOIDCJoinChecksTargetBeforeSignIn(t *testing.T) {
	var network, key [32]byte
	network[0], key[0] = 1, 2
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/oidc/providers" {
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Vandra-Node-Enrollment", "1")
		w.Header().Set("Vandra-Network", fmt.Sprintf("%x", network))
		w.Header().Set("Vandra-Node", fmt.Sprintf("%x", key))
		_, _ = w.Write([]byte(`[{"id":"work"}]`))
	}))
	defer site.Close()
	original := joinHTTP
	joinHTTP = site.Client()
	t.Cleanup(func() { joinHTTP = original })
	dir := shortDir(t)
	var out bytes.Buffer
	link := knockLink(site.URL, network, [32]byte{3})
	if err := Join(t.Context(), JoinConfig{Dir: dir, Name: "Laptop", Out: &out}, link); err == nil || !strings.Contains(err.Error(), "differs from the invite") || out.Len() != 0 {
		t.Fatalf("different target: %v, %q", err, out.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	prompt := cancelJoin{&out, cancel}
	if err := Join(ctx, JoinConfig{Dir: dir, Name: "Laptop", Out: prompt}, site.URL); !errors.Is(err, context.Canceled) || !strings.HasPrefix(out.String(), "Sign in: "+site.URL+"/") {
		t.Fatalf("cancelled sign-in: %v, %q", err, out.String())
	}
}

type cancelJoin struct {
	out    *bytes.Buffer
	cancel context.CancelFunc
}

func (c cancelJoin) Write(p []byte) (int, error) { c.cancel(); return c.out.Write(p) }

func TestLANEnrollmentRequiresFreshProofFromInvitedNode(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://node.example.test"
	settings := &admissionSettings{
		stored: map[string]admissionStored{"oidc": {Enabled: true, Values: map[string]any{"origin": origin}}},
		ready:  map[string]bool{"oidc": true},
	}
	probe := nodeProbe(id, &entry{}, func(*http.Request) bool { return true }, trustedPairingHosts{}, settings)
	lan := httptest.NewServer(probe)
	defer lan.Close()
	invite := joinInvite{url: strings.Replace(lan.URL, "http:", "ws:", 1) + "/ws", network: id.Network, remote: id.Keypair.Public}
	if got, err := discoverEnrollment(t.Context(), invite); err != nil || got != origin {
		t.Fatalf("signed origin: %q, %v", got, err)
	}

	challenge := oauth2.GenerateVerifier()
	ad := id.advertiseEnrollment(challenge, origin)
	for _, tc := range []string{"another Node", "another Network", "replay", "changed origin", "missing proof"} {
		t.Run(tc, func(t *testing.T) {
			target, claim, nonce := invite, *ad, challenge
			switch tc {
			case "another Node":
				target.remote[0] ^= 1
			case "another Network":
				target.network[0] ^= 1
			case "replay":
				nonce = oauth2.GenerateVerifier()
			case "changed origin":
				claim.Origin = "https://other.example.test"
			case "missing proof":
				claim.Proof = nil
			}
			if got, err := claim.verify(target, nonce); err == nil || got != "" {
				t.Fatalf("accepted invalid origin: %q", got)
			}
		})
	}
}

func TestUnavailableOIDCProbePreservesPinnedInvitation(t *testing.T) {
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty/auth/oidc/providers" {
			w.Header().Set("Vandra-Node-Enrollment", "1")
			_, _ = w.Write([]byte("[]"))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(site.Close)
	original := joinHTTP
	joinHTTP = site.Client()
	t.Cleanup(func() { joinHTTP = original })
	invite := joinInvite{url: strings.Replace(site.URL, "https:", "wss:", 1) + "/ws", network: [32]byte{1}, remote: [32]byte{2}, secret: []byte("test invite")}
	check := func(base string) {
		t.Helper()
		var out bytes.Buffer
		got, evidence, err := joinWithOIDC(t.Context(), invite, base, "Studio", &out)
		if err != nil || got.url != invite.url || got.network != invite.network || got.remote != invite.remote || !bytes.Equal(got.secret, invite.secret) || evidence != nil || out.Len() != 0 {
			t.Fatalf("manual invitation changed: %+v, %v", got, err)
		}
		if _, _, err := joinWithOIDC(t.Context(), joinInvite{}, base, "Studio", &out); err == nil || out.Len() != 0 {
			t.Fatal("origin without an invitation fell back to manual pairing")
		}
	}
	check(site.URL)
	check(site.URL + "/empty")
	site.Close()
	check(site.URL)
}
