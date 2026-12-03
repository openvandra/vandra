package oidc

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/admission"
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
	for key, value := range map[string]string{
		"VANDRA_OIDC_ORIGIN":                       "https://node.example.test",
		"VANDRA_OIDC_PROVIDERS_WORK_ISSUER":        "https://id.example.test",
		"VANDRA_OIDC_PROVIDERS_WORK_CLIENT_ID":     "web",
		"VANDRA_OIDC_PROVIDERS_WORK_CLIENT_SECRET": "synthetic",
		"VANDRA_OIDC_PROVIDERS_WORK_SUBJECTS":      "member",
	} {
		t.Setenv(key, value)
	}
	p, err := admission.Start(t.Context(), "oidc", []string{os.Args[0], "oidc-fixture"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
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
	t.Setenv("VANDRA_OIDC_PROVIDERS_WORK_SUBJECTS", "*")
	if bad, err := admission.Start(t.Context(), "oidc", []string{os.Args[0], "oidc-fixture"}, t.TempDir()); err == nil {
		bad.Close()
		t.Fatal("invalid plugin configuration started")
	}
}
