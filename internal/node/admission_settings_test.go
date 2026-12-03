package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/admission"
)

func TestAdmissionConfigurationStorageAndLiveGate(t *testing.T) {
	dir := t.TempDir()
	settings, err := loadAdmissionSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := admission.Start(t.Context(), "oidc", []string{os.Args[0], "admission-plugin", "oidc"}, filepath.Join(dir, "admission", "oidc"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = settings.add(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	a := &admissions{now: time.Now, plugins: []*admissionVerifier{{plugin: p, enabled: func() bool { return settings.enabled("oidc") }}}}
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerAdmissionHTTP(mux, id, a)
	response := func() int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "https://node.example.test/auth/oidc/providers", nil))
		return w.Code
	}
	if response() != 404 || a.hasHTTP() {
		t.Fatal("disabled route exposed")
	}
	values := []byte(`{"origin":"https://node.example.test","providers":[{"id":"work","issuer":"https://id.example.test","clientId":"web","subjects":"member"}]}`)
	const secret = "synthetic-private-client-secret"
	info, err := settings.ConfigureAdmission(t.Context(), "oidc", true, values, map[string]string{"/providers/0/clientSecret": secret})
	if err != nil {
		t.Fatal(err)
	}
	if !info.Enabled || !info.Secrets["/providers/0/clientSecret"] || !a.hasHTTP() || response() != 200 {
		t.Fatal("configured plugin not live")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "admission.json"))
	if err != nil {
		t.Fatal(err)
	}
	published, _ := json.Marshal(info)
	if strings.Contains(string(raw), secret) || strings.Contains(string(published), secret) {
		t.Fatal("Node retained a secret")
	}
	bad := []byte(strings.Replace(string(values), "https://node.example.test", "http://node.example.test", 1))
	if _, err = settings.ConfigureAdmission(t.Context(), "oidc", false, bad, nil); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "admission.json"))
	if string(raw) != string(after) || !settings.enabled("oidc") || response() != 200 {
		t.Fatal("failed configuration changed state")
	}
	if _, err = settings.ConfigureAdmission(t.Context(), "oidc", false, values, nil); err != nil {
		t.Fatal(err)
	}
	if response() != 404 || a.hasHTTP() {
		t.Fatal("disabled plugin serves HTTP")
	}
	if _, _, ok := a.verify(t.Context(), fixturePair("oidc", "allow")); ok {
		t.Fatal("disabled plugin verifies")
	}
	p.Close()
	again, err := loadAdmissionSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := admission.Start(t.Context(), "oidc", []string{os.Args[0], "admission-plugin", "oidc"}, filepath.Join(dir, "admission", "oidc"))
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err = again.add(t.Context(), restarted); err != nil {
		t.Fatal(err)
	}
	if again.enabled("oidc") || !again.info("oidc").Secrets["/providers/0/clientSecret"] {
		t.Fatal("persisted state lost")
	}
	cleared, err := again.ConfigureAdmission(t.Context(), "oidc", false, values, map[string]string{"/providers/0/clientSecret": ""})
	if err != nil || cleared.Secrets["/providers/0/clientSecret"] {
		t.Fatalf("secret clear: %v", err)
	}
	private, err := os.ReadFile(filepath.Join(dir, "admission", "oidc", "secrets.json"))
	if err != nil || strings.Contains(string(private), secret) {
		t.Fatal("plugin retained cleared secret")
	}

}
