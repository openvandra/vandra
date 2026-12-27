package main

import (
	"encoding/json"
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
		{[]string{"--threshold", "300000"}, "node.compactPolicy", `{"compactThreshold":300000}`},
		{[]string{"--session", "example", "--threshold", "inherit"}, "session.update", `{"compactThreshold":-1,"session":"example"}`},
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

func TestSessionParentCommand(t *testing.T) {
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	for _, arg := range []string{"vandra://example/session/parent", "root"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var m map[string]string
			want := arg
			if arg == "root" {
				want = ""
			}
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil || r.URL.Path != "/api/session.update" || m["session"] != "example" {
				t.Errorf("unexpected update %v %v", m, err)
			}
			if got, ok := m["parent"]; !ok || got != want {
				t.Errorf("parent: %v", m)
			}
			_, _ = w.Write([]byte("{}"))
		}))
		err := runSessionParent([]string{"--node", srv.URL, "example", arg}, io.Discard)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPISessionListFlags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var args struct {
			Cursor string
			Limit  int
		}
		if r.URL.Path != "/api/session.list" || json.NewDecoder(r.Body).Decode(&args) != nil || args.Cursor != "next" || args.Limit != 2 {
			t.Errorf("unexpected request %s %v", r.URL.Path, args)
		}
		_, _ = w.Write([]byte(`{"sessions":[]}`))
	}))
	defer srv.Close()
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	if err := runAPI([]string{"session.list", "--node", srv.URL, "--cursor", "next", "--limit", "2"}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
}
