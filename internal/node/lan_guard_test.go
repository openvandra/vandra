package node

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLANGuard(t *testing.T) {
	for _, tc := range []struct {
		remote string
		allow  bool
	}{
		{"10.0.0.1:1234", true}, {"172.16.1.2:1234", true}, {"192.168.1.2:1234", true},
		{"169.254.1.2:1234", true}, {"[fd00::1]:1234", true}, {"[fe80::1%test0]:1234", true},
		{"127.0.0.1:1234", true}, {"[::1]:1234", true}, {"[::ffff:127.0.0.1]:1234", true},
		{"8.8.8.8:1234", false}, {"[2001:4860::1]:1234", false}, {"172.32.0.1:1234", false},
		{"0.0.0.0:1234", false}, {"[::]:1234", false}, {"224.0.0.1:1234", false}, {"[ff02::1]:1234", false},
		{"unparsable", false}, {"private.test:1234", false}, {"10.0.0.1", false},
	} {
		t.Run(tc.remote, func(t *testing.T) {
			called := false
			handler := lanGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			}))
			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			r.RemoteAddr = tc.remote
			// Forwarded headers cannot grant access to an otherwise rejected remote.
			r.Header.Set("X-Forwarded-For", "10.0.0.1")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if called != tc.allow {
				t.Fatalf("handler called = %v, want %v", called, tc.allow)
			}
			if tc.allow {
				if w.Code != http.StatusNoContent {
					t.Fatalf("allowed status = %d", w.Code)
				}
			} else if w.Code != http.StatusForbidden || w.Body.String() != "Forbidden\n" {
				t.Fatalf("rejection = %d %q", w.Code, w.Body.String())
			}
		})
	}
}
