package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPITakesFlagsAfterTheMethod(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()
	t.Setenv("VANDRA_TOKEN", "vandra_token")
	if err := runAPI([]string{"events", "--cursor", "c.1", "--limit", "5", "--node", srv.URL}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got != "/api/events?cursor=c.1&limit=5" {
		t.Fatalf("asked %s", got)
	}
	if err := runAPI([]string{"--node", srv.URL, "session.list", "{}", "extra"}, io.Discard); err == nil {
		t.Fatal("took a third argument")
	}
}

func TestCompactCommandUsesTokenAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil || r.URL.Path != "/api/session.compact" || m["session"] != "example" || m["priority"] != "urgent" {
			t.Errorf("unexpected request %v %v", m, err)
		}
		_, _ = w.Write([]byte(`{"state":"queued"}`))
	}))
	defer srv.Close()
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	if err := runCompact("compact", []string{"example", "--priority", "urgent", "--node", srv.URL}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestCompactPolicyCommand(t *testing.T) {
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	for _, tc := range []struct {
		args         []string
		method, body string
	}{
		{nil, "node.compactPolicy", "{}"},
		{[]string{"off"}, "node.compactPolicy", `{"enabled":false}`},
		{[]string{"on"}, "node.compactPolicy", `{"enabled":true}`},
		{[]string{"--session", "example"}, "session.compactPolicy", `{"session":"example"}`},
		{[]string{"inherit", "--session", "example"}, "session.update", `{"compactPriority":"inherit","session":"example"}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil || r.URL.Path != "/api/"+tc.method || string(b) != tc.body {
				t.Errorf("%s %s %v", r.URL.Path, b, err)
			}
			_, _ = w.Write([]byte("{}"))
		}))
		err := runCompact("compact-policy", append(tc.args, "--node", srv.URL), io.Discard)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
