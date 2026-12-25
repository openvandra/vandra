package node

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/admission"
)

func init() {
	if len(os.Args) != 4 || os.Args[1] != "admission-fixture" {
		return
	}
	id, mode := os.Args[2], os.Args[3]
	var dir string
	err := admission.Serve(os.Stdin, os.Stdout, func(method string, params json.RawMessage) (any, error) {
		if method == "initialize" {
			var init struct {
				Dir string `json:"dir"`
			}
			if err := json.Unmarshal(params, &init); err != nil {
				return nil, err
			}
			dir = init.Dir
			if mode == "identity" {
				id = "impostor"
			}
			caps := []string{"knock"}
			if mode == "http" {
				caps = append(caps, "http")
			}
			return admission.Identity{ID: id, Name: "Synthetic", Capabilities: caps, Config: json.RawMessage(`{"type":"object"}`)}, nil
		}
		if method == "configure" {
			if mode == "refuse-config" {
				return nil, errors.New("refused")
			}
			if mode == "configure-crash-once" {
				marker := filepath.Join(dir, "configured")
				if _, err := os.Stat(marker); os.IsNotExist(err) {
					_ = os.WriteFile(marker, []byte("synthetic"), 0o600)
					os.Exit(1)
				}
			}
			return admission.ConfigurationStatus{Secrets: map[string]bool{}}, nil
		}
		if method == "http" && mode == "http" {
			return admission.HTTPResponse{Status: 200, Header: map[string][]string{"Access-Control-Allow-Origin": {"https://web.example.test"}}, Body: params}, nil
		}
		if mode == "verify-blocked" && method == "verify" {
			_ = os.WriteFile(filepath.Join(dir, "verifying"), []byte("synthetic"), 0o600)
			for {
				if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
		}
		if mode == "crash-once" {
			marker := filepath.Join(dir, "crashed")
			if _, err := os.Stat(marker); os.IsNotExist(err) {
				if err := os.WriteFile(marker, []byte("synthetic"), 0o600); err != nil {
					return nil, err
				}
				os.Exit(1)
			}
		}
		if mode == "crash" {
			os.Exit(1)
		}
		if mode == "timeout" {
			time.Sleep(time.Minute)
		}
		var v admission.Verification
		if err := json.Unmarshal(params, &v); err != nil {
			return nil, err
		}
		// Extra fields cannot ask the Node for a higher role.
		return map[string]any{"allow": string(v.Evidence) == "allow" && v.DevicePublicKey == (keywire.Key{7}).String(), "subject": "synthetic-user", "owner": true, "relay": true}, nil
	})
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func admissionFixture(t *testing.T, id, mode string) *admission.Plugin {
	t.Helper()
	exe, _ := os.Executable()
	p, err := admission.Start(t.Context(), id, []string{exe, "admission-fixture", id, mode}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func fixturePair(id, evidence string) keywire.Pairing {
	return keywire.Pairing{Key: keywire.Key{7}, Method: keywire.PairKnock, Code: "123456", Request: keywire.PairRequest{Kind: keywire.PairDevice, Name: "Synthetic", Data: encodePairData(pairData{Admission: id, Evidence: []byte(evidence)})}}
}

func TestAdmissionLimitsAndMemberBoundary(t *testing.T) {
	p := admissionFixture(t, "example", "normal")
	q := admissionFixture(t, "other", "normal")
	now := time.Unix(1000, 0)
	a := &admissions{now: func() time.Time { return now }, plugins: []*admissionVerifier{
		{plugin: p, enabled: func() bool { return true }}, {plugin: q, enabled: func() bool { return true }},
	}}
	attempt := fixturePair("example", "allow")
	for _, kind := range []keywire.PairKind{keywire.PairNode, keywire.PairKind(3)} {
		attempt.Request.Kind = kind
		if _, _, allow := a.verify(t.Context(), attempt); allow {
			t.Fatal("plugin admitted a non-member")
		}
	}
	attempt.Request.Kind = keywire.PairDevice
	for range entryTries * 2 {
		if id, subject, allow := a.verify(t.Context(), attempt); !allow || id != "example" || subject != "synthetic-user" {
			t.Fatal("successful verifications consumed the budget")
		}
	}
	if a.tries != 0 || a.plugins[0].tries != 0 {
		t.Fatal("successful verification was not refunded")
	}
	for range entryTries {
		if _, _, allow := a.verify(t.Context(), fixturePair("example", "wrong")); allow {
			t.Fatal("invalid evidence admitted")
		}
	}
	for _, id := range []string{"example", "other"} {
		if _, _, allow := a.verify(t.Context(), fixturePair(id, "allow")); allow {
			t.Fatal("global rate limit bypassed")
		}
	}
	now = now.Add(time.Minute)
	if _, _, allow := a.verify(t.Context(), attempt); !allow {
		t.Fatal("rate limit did not expire")
	}
	// A disabled plugin is never consulted.
	a.plugins[0].enabled = func() bool { return false }
	if _, _, allow := a.verify(t.Context(), attempt); allow {
		t.Fatal("disabled plugin admitted")
	}
}

func TestAdmissionFailureLeavesHumanApproval(t *testing.T) {
	for _, mode := range []string{"crash-once", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			p := admissionFixture(t, "example", mode)
			waiting := &pairings{}
			waiting.init()
			h := newPairingHub(waiting, nil, nil, slog.New(slog.DiscardHandler), func() {}, nil)
			h.admission.plugins = []*admissionVerifier{{plugin: p, enabled: func() bool { return true }}}
			// Let the plugin call's own deadline expire while the pairing stays alive.
			done := make(chan keywire.Approval, 1)
			go func() { done <- h.approve(context.Background(), fixturePair("example", "allow")) }()
			eventually(t, func() bool { return len(waiting.list()) == 1 })
			if !waiting.answer(waiting.list()[0].ID, true) {
				t.Fatal("human answer refused")
			}
			result := <-done
			if !result.Allow || result.Temporary || decodeDeviceMeta(result.Meta).AdmissionPlugin != "" {
				t.Fatalf("human approval: %+v", result)
			}
			if mode == "crash-once" {
				time.Sleep(3100 * time.Millisecond)
				next, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				recovered := h.approve(next, fixturePair("example", "allow"))
				if !recovered.Allow || decodeDeviceMeta(recovered.Meta).AdmissionPlugin != "example" {
					t.Fatal("next knock was not verified after restart")
				}
			}
		})
	}
}

func TestAdmissionProvenanceAndRevocationPersist(t *testing.T) {
	dir := shortDir(t)
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	keys := []keywire.Key{{1}, {2}, {3}}
	for i, key := range keys {
		meta := deviceMetadata{OS: "linux"}
		if i != 2 {
			meta.AdmissionPlugin, meta.AdmissionSubject = "example", "synthetic-user"
		}
		if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Synthetic", Meta: encodeDeviceMeta(meta), Expires: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	again, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := deviceByKey(again, keys[0]); got.AdmissionPlugin != "example" || got.AdmissionSubject != "synthetic-user" {
		t.Fatalf("lost provenance: %+v", got)
	}
	if _, err := again.revokePlugin(""); err == nil {
		t.Fatal("empty id could revoke human admissions")
	}
	if n, err := again.revokePlugin("example"); err != nil || n != 2 {
		t.Fatalf("revoke: %d %v", n, err)
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if isAdmitted(stored, keys[0]) || isAdmitted(stored, keys[1]) || !isAdmitted(stored, keys[2]) {
		t.Fatal("revocation did not preserve the human admission")
	}
}

func TestAdmissionInitializationFailureKeepsHumanApproval(t *testing.T) {
	exe, _ := os.Executable()
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks(), AdmissionPlugins: []AdmissionPlugin{{ID: "example", Argv: []string{exe, "admission-fixture", "example", "identity"}}}})
	kp, _ := keywire.GenerateKeypair()
	c := client(t, n.network, kp)
	if _, err := pairAllowed(t, n, c, n.secret); err != nil {
		t.Fatal(err)
	}
	if member, _ := published.manager.Standing(kp.Public.String()); !member {
		t.Fatal("unavailable plugin disabled human approval")
	}
}

func TestOIDCOwnerApproval(t *testing.T) {
	const origin = "https://target.example.test"
	plugin := admissionFixture(t, "oidc", "normal")
	waiting := &pairings{}
	waiting.init()
	h := newPairingHub(waiting, nil, nil, slog.New(slog.DiscardHandler), func() {}, nil)
	h.admission.plugins = []*admissionVerifier{{plugin: plugin, enabled: func() bool { return true }}}
	attempt := fixturePair("oidc", "allow")
	attempt.Request.Kind = keywire.PairNode
	ctx := context.WithValue(t.Context(), trustedPairingRequest{}, true)
	if h.approve(ctx, attempt).Allow {
		t.Fatal("browser socket admitted a Node")
	}
	ctx = context.WithValue(ctx, nodeEnrollmentOrigin{}, origin)
	approval := h.approve(ctx, attempt)
	if !approval.Allow || len(approval.Meta) > 0 {
		t.Fatal("owner must sign its own metadata")
	}
	attempt.Request.Data = encodePairData(pairData{Password: "allow"})
	if h.approve(ctx, attempt).Allow {
		t.Fatal("password admitted a Node")
	}
}
