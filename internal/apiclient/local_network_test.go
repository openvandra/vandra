package apiclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestMCPHintsOnlyForBlockedLocalConnections(t *testing.T) {
	for _, host := range []string{"studio.local", "node.example.com"} {
		c, err := New("https://"+host, "vandra_test")
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH}
		}}
		err = c.ServeMCP(t.Context(), strings.NewReader(""), io.Discard)
		if !errors.Is(err, syscall.EHOSTUNREACH) {
			t.Fatalf("lost connection error: %v", err)
		}
		want := runtime.GOOS == "darwin" && host == "studio.local"
		for _, step := range []string{"System Settings", "Privacy & Security", "Local Network", "turn on Vandra", "retry", "Contents/Helpers/vandra"} {
			if strings.Contains(err.Error(), step) != want {
				t.Fatalf("unexpected guidance for %s: %v", host, err)
			}
		}
	}
}

func TestLocalNetworkHintUsesTheDialAddress(t *testing.T) {
	for _, tc := range []struct {
		addr net.Addr
		lan  bool
	}{
		{&net.TCPAddr{IP: net.ParseIP("fe80::1")}, true},
		{&net.TCPAddr{IP: net.ParseIP("203.0.113.9")}, false},
		{&net.UnixAddr{Name: "control", Net: "unix"}, false},
	} {
		cause := &net.OpError{Op: "dial", Addr: tc.addr, Err: syscall.EACCES}
		err := LocalNetworkError(cause, false)
		if !errors.Is(err, cause) || (err != cause) != (runtime.GOOS == "darwin" && tc.lan) {
			t.Errorf("unexpected result for %v: %v", tc.addr, err)
		}
	}
}
