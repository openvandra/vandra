package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompactThresholdAndHistory(t *testing.T) {
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	for _, tc := range []struct{ args, method, body string }{
		{"--threshold off", "node.compactPolicy", `{"compactThreshold":0}`},
		{"--session example --threshold off", "session.update", `{"compactThreshold":0,"session":"example"}`},
		{"--page 3 --session example", "session.compactPolicy", `{"page":3,"session":"example"}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != "/api/"+tc.method || string(b) != tc.body {
					t.Errorf("%s %s %v", r.URL.Path, b, err)
				}
				_, _ = w.Write([]byte("{}"))
			}))
			defer srv.Close()
			if err := runCompact("compact-policy", append(strings.Fields(tc.args), "--node", srv.URL), io.Discard); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompactPolicyRejectsInvalidThresholdAndPage(t *testing.T) {
	t.Setenv("VANDRA_TOKEN", "vandra_synthetic")
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid flags reached %s", r.URL.Path)
	}))
	defer srv.Close()
	for _, args := range []string{
		"--threshold=", "--threshold -1", "--threshold 1000001", "--threshold inherit", "--threshold off on",
		"--page 3", "--session example --page 4294967296", "--session example --page 0 --threshold off",
		"--session example --page 2 on",
	} {
		if err := runCompact("compact-policy", append(strings.Fields(args), "--node", srv.URL), io.Discard); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
}
