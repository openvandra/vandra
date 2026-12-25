package node

import (
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestNodeEndpointsOrderAndLimit(t *testing.T) {
	user := []string{"wss://user.test/ws", "ws://10.0.0.1:7878/ws"}
	https := app.HTTPSInfo{URL: "https://secure.test:7443/"}
	lan := app.LANInfo{URLs: []string{"http://[fd00::1]:7878/", "http://10.0.0.1:7878/", "http://node.local:7878/", "http://[fe80::1%25test0]:7878/", "http://10.0.0.2:7878/", "http://[fd00::2]:7878/"}}
	want := []string{"wss://user.test/ws", "ws://10.0.0.1:7878/ws", "wss://secure.test:7443/ws", "ws://node.local:7878/ws", "ws://10.0.0.2:7878/ws", "ws://[fd00::1]:7878/ws"}
	if got := nodeEndpoints(user, https, lan); !slices.Equal(got, want) {
		t.Fatalf("endpoints = %v, want %v", got, want)
	}
}

func TestNodeEndpointsSkipInvalidAndZoned(t *testing.T) {
	lan := app.LANInfo{URLs: []string{"http://[fe80::1%25test0]:7878/", "http://[fd00::1]:7878/", "http://10.0.0.1:7878/", "http://node.local:7878/", "broken", "http://public.test/"}}
	want := []string{"ws://node.local:7878/ws", "ws://10.0.0.1:7878/ws", "ws://[fd00::1]:7878/ws"}
	if got := nodeEndpoints([]string{"bad"}, app.HTTPSInfo{}, lan); !slices.Equal(got, want) {
		t.Fatalf("endpoints = %v", got)
	}
}

func TestNodeEndpointsSkipTransportInvalidURLs(t *testing.T) {
	got := nodeEndpoints([]string{"ws://user.test/ws?query", "wss://valid.test/ws"}, app.HTTPSInfo{URL: "https://UPPER.test/"}, app.LANInfo{URLs: []string{"http://bad_name.local/", "http://node.local/"}})
	want := []string{"wss://valid.test/ws", "ws://node.local/ws"}
	if !slices.Equal(got, want) {
		t.Fatalf("endpoints = %v, want %v", got, want)
	}
}
