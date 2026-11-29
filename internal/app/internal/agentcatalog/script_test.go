package agentcatalog

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDownloadScriptStaysOnItsHostsAndCleansUp(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/install.sh":
			_, _ = w.Write([]byte("echo installed\n"))
		case "/away":
			// example.com reaches the same server, under a host not
			// allowed.
			http.Redirect(w, r, "https://example.com/install.sh", http.StatusFound)
		case "/big":
			_, _ = w.Write(make([]byte, MaxScript+1))
		}
	}))
	defer srv.Close()
	hosts := []string{"127.0.0.1"}
	client := srv.Client()
	tr := client.Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	client.Transport = tr

	for _, path := range []string{"/away", "/big"} {
		if s, err := download(context.Background(), client, srv.URL+path, hosts); err == nil {
			_ = s.Remove()
			t.Errorf("%s: downloaded", path)
		}
	}
	if _, err := download(context.Background(), client, srv.URL+"/install.sh", []string{"example.com"}); err == nil {
		t.Error("downloaded from a host not allowed")
	}

	s, err := download(context.Background(), client, srv.URL+"/install.sh", hosts)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.dir)
	if err != nil || (info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') || !strings.HasSuffix(s.Path, "install.sh") {
		t.Fatalf("installer dir %v %v", info, err)
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("installer dir left behind: %v", err)
	}
}
