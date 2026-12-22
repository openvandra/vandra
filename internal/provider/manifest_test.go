package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestManifests(t *testing.T) {
	for _, kind := range []string{Endpoint, ClaudeAccount, Bridge} {
		manifest, err := Shipped(kind)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(manifest)
		if _, err = ParseManifest(data); err != nil {
			t.Fatal(err)
		}
		if kind != Endpoint {
			manifest.Fetch = []Template{EndpointModels()}
			manifest.Models = "fetched"
			if manifest.Validate() == nil {
				t.Fatal("fetch", kind)
			}
		}
	}
	for _, field := range []string{"command", "env", "environment", "headers", "argv", "other_entry"} {
		manifest, _ := Shipped(Endpoint)
		manifest.EntrySchema.Properties[field] = Property{Type: "string"}
		if manifest.Validate() == nil {
			t.Error(field)
		}
	}
	for _, field := range []string{"key", "base"} {
		manifest, _ := Shipped(Endpoint)
		manifest.EntrySchema.Properties["duplicate"] = manifest.EntrySchema.Properties[field]
		if manifest.Validate() == nil {
			t.Error(field)
		}
	}
}

func TestTemplates(t *testing.T) {
	template := EndpointModels()
	for _, path := range []string{"/v1/messages", "/v1/responses", "/v1/chat/completions", "/api/images/generations", "/a/{b}/{c}/{d}/{e}/{f}", "/../models"} {
		invalid := template
		invalid.Path = path
		if invalid.Validate() == nil {
			t.Error(path)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		invalid := template
		invalid.Method = method
		if invalid.Validate() == nil {
			t.Error(method)
		}
	}
	invalid := template
	invalid.Query = []string{"a", "b", "c", "d", "e"}
	if invalid.Validate() == nil {
		t.Fatal("query")
	}
	for _, raw := range []string{`{"json":{"x":{"at":"/x","type":"object"}}}`, `{"json":{"x":{"at":"/~2","type":"number"}}}`, `{"json":{"x":{"at":"/x","type":"enum","values":["` + strings.Repeat("x", 65) + `"]}}}`} {
		invalid := template
		invalid.Project = json.RawMessage(raw)
		if invalid.Validate() == nil {
			t.Error(raw)
		}
	}
	const base = "https://example.org:443"
	digest, err := template.Digest(base, false)
	again, _ := template.Digest(base, false)
	other, _ := template.Digest("https://example.org:443/api", false)
	template.Credential = true
	credential, _ := template.Digest(base, false)
	if err != nil || digest != again || digest == other || digest == credential {
		t.Fatal("grant digest", err)
	}
}
