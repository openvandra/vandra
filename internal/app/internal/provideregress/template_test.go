package provideregress

import (
	"encoding/json"
	"testing"

	"github.com/openvandra/vandra/internal/provider"
)

func TestTemplate(t *testing.T) {
	dest, err := Parse("https://example.org", false, false)
	if err != nil {
		t.Fatal(err)
	}
	template := provider.EndpointModels()
	if _, err := dest.Digest(template); err != nil {
		t.Fatal("models projection", err)
	}
	for _, path := range []string{"/v1/messages", "/v1/responses", "/v1/chat/completions", "/api/images/generations", "/../quota", "//other", "/a/{a}/{b}/{c}/{d}/{e}"} {
		template.Path = path
		if _, err := dest.Digest(template); err == nil {
			t.Errorf("allowed %s", path)
		}
	}
	template.Path = "/v1/{operation}"
	template.Method = "POST"
	if _, err := dest.Digest(template); err == nil {
		t.Fatal("POST")
	}
	template.Method = "GET"
	template.Query = []string{"page"}
	for _, value := range []string{"messages", "responses", "..", "a/b", "a%20b"} {
		if _, err := dest.expand(template, map[string]string{"operation": value}); err == nil {
			t.Fatal(value)
		}
	}
	target, err := dest.expand(template, map[string]string{"operation": "models", "page": "next"})
	if err != nil || target != "https://example.org:443/v1/models?page=next" {
		t.Fatal(target, err)
	}
}

func TestFields(t *testing.T) {
	project, err := parseProjection([]byte(`{"json":{"balance":{"at":"/a~1b/0","type":"number"},"state":{"at":"/state","type":"enum","values":["ok"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"a/b":[7],"state":"ok","ignored":"other"}`)
	result, err := project.apply(body, nil)
	if err != nil || string(result) != `{"balance":7,"state":"ok"}` {
		t.Fatal(string(result), err)
	}
	if _, err := project.apply(body, encodings("balance")); err != ErrReflected {
		t.Fatal("projection leak")
	}
	if _, err := project.apply(json.RawMessage(`{"a/b":[7],"state":"bad"}`), nil); err != ErrResponse {
		t.Fatal("enum")
	}
}
