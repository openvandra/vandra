package app

import (
	"net/http"
	"testing"
)

// A site that says it may not be framed is told apart from one that lets
// any site frame it.
func TestFramedBy(t *testing.T) {
	for _, tc := range []struct {
		header http.Header
		want   bool
	}{
		{http.Header{}, true},
		{http.Header{"X-Frame-Options": {"DENY"}}, false},
		{http.Header{"X-Frame-Options": {"sameorigin"}}, false},
		{http.Header{"Content-Security-Policy": {"default-src 'self'; frame-ancestors 'self'"}}, false},
		{http.Header{"Content-Security-Policy": {"frame-ancestors 'none'"}}, false},
		{http.Header{"Content-Security-Policy": {"frame-ancestors *"}}, true},
		{http.Header{"Content-Security-Policy": {"script-src 'self'"}}, true},
	} {
		if got := framedBy(tc.header); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.header, got, tc.want)
		}
	}
}
