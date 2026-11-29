package node

import (
	"io"
	"net/http"
	"testing"
	"time"
)

func TestLANShutdownIsBoundedAcrossListeners(t *testing.T) {
	m, n := testLANManager(t, t.TempDir(), nil)
	n.set("10.0.0.1", "192.168.1.2")
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	m.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	})
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	requests := make(chan struct{}, 2)
	servers := lanServers(m)
	for _, s := range servers {
		go func() {
			defer func() { requests <- struct{}{} }()
			client := &http.Client{Timeout: 5 * time.Second}
			if resp, err := client.Get("http://" + s.listener.Addr().String() + "/"); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
	}
	for range servers {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("request did not reach LAN server")
		}
	}
	started := time.Now()
	if _, err := m.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %v for two listeners", elapsed)
	}
	for range servers {
		select {
		case <-requests:
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown did not close the connection")
		}
	}
}
