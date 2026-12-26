package oidc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/admission"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "oidc-fixture" {
		if Serve(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestShippedPluginHTTP(t *testing.T) {
	dir := t.TempDir()
	p, err := admission.Start(t.Context(), "oidc", []string{os.Args[0], "oidc-fixture"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c := admission.Configuration{Values: map[string]any{"origin": "https://node.example.test", "providers": []any{map[string]any{"id": "work", "issuer": "https://id.example.test", "clientId": "web", "subjects": "member"}}}, Secrets: map[string]string{"/providers/0/clientSecret": "synthetic"}}
	if _, err := p.Configure(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	q := admission.HTTPRequest{Method: "GET", URI: "/auth/oidc/providers", Host: "node.example.test", Secure: true, RemoteAddr: "192.0.2.1:1234"}
	res, err := p.HTTP(t.Context(), q)
	var choices []struct {
		ID string `json:"id"`
	}
	if err != nil || res.Status != 200 || json.Unmarshal(res.Body, &choices) != nil || len(choices) != 1 || choices[0].ID != "work" {
		t.Fatalf("shipped HTTP: %+v %v", res, err)
	}
	q.Secure = false
	if res, err = p.HTTP(t.Context(), q); err != nil || res.Status != 404 {
		t.Fatalf("insecure HTTP accepted: %+v %v", res, err)
	}
	if d, err := p.Verify(t.Context(), admission.Verification{DevicePublicKey: strings.Repeat("01", 32), Evidence: []byte("synthetic")}); err != nil || d.Allow {
		t.Fatalf("unapproved evidence admitted: %+v %v", d, err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, "secrets.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("OIDC secret file is not private")
	}
	c.Values["providers"].([]any)[0].(map[string]any)["subjects"] = "*"
	if _, err := p.Configure(t.Context(), c); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if string(before) != string(after) {
		t.Fatal("failed configure changed secrets")
	}
	q.Secure = true
	if res, err = p.HTTP(t.Context(), q); err != nil || res.Status != 200 {
		t.Fatal("failed configure changed active configuration")
	}
}
