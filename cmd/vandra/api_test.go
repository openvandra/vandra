package main

import (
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
