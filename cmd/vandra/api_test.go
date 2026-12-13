package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func TestAPITakesFlagsAfterTheMethod(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()
	t.Setenv("VANDRA_TOKEN", "vandra_token")
	if err := runAPI([]string{"events", "--cursor", "c.1", "--limit", "5", "--node", srv.URL}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got != "/api/events?cursor=c.1&limit=5" {
		t.Fatalf("asked %s", got)
	}
	if err := runAPI([]string{"--node", srv.URL, "session.list", "{}", "extra"}, nil, io.Discard); err == nil {
		t.Fatal("took a third argument")
	}
}

func TestAPIStandardInput(t *testing.T) {
	body := `{"text":"` + strings.Repeat("a", (1<<20)-12) + "\"}\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.Path != "/api/session.search" || string(got) != body {
			t.Errorf("unexpected request %s %s (%d bytes): %v", r.Method, r.URL.Path, len(got), err)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	t.Setenv("VANDRA_TOKEN", "vandra_test")
	args := []string{"session.search", "-", "--node", srv.URL}
	if err := runAPI(args, strings.NewReader(body), io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "null", "[]", "{", "{}{}", body + " "} {
		if err := runAPI(args, strings.NewReader(bad), io.Discard); err == nil {
			t.Errorf("accepted invalid input (%d bytes)", len(bad))
		}
	}
	if err := runAPI(args, iotest.ErrReader(io.ErrUnexpectedEOF), io.Discard); err != io.ErrUnexpectedEOF {
		t.Fatalf("read error: %v", err)
	}
	for _, body := range []string{"-", "{}", ""} {
		if err := runAPI([]string{"events", body, "--node", srv.URL}, nil, io.Discard); err == nil {
			t.Errorf("events accepted request body %q", body)
		}
	}
}
