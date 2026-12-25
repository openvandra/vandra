package node

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/admission"
)

func TestAdmissionHTTPForwardingAndLimits(t *testing.T) {
	plugin := admissionFixture(t, "example", "http")
	a := &admissions{plugins: []*admissionVerifier{{plugin: plugin, enabled: func() bool { return true }}}}
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerAdmissionHTTP(mux, id, a)
	request := func(method, body string) *http.Request {
		r := httptest.NewRequest(method, "https://node.example.test/auth/example/flow", strings.NewReader(body))
		r.RemoteAddr = "192.0.2.1:1234"
		r.Header.Set("Origin", "https://web.example.test")
		r.Header.Set("Authorization", "synthetic")
		r.Header.Set("X-Forwarded-For", "198.51.100.1")
		return r
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, request("POST", "synthetic"))
	var q admission.HTTPRequest
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &q) != nil {
		t.Fatalf("HTTP forwarding: %d %s", w.Code, w.Body)
	}
	if string(q.Body) != "synthetic" || !q.Secure || q.RemoteAddr != "192.0.2.1:1234" || len(q.Header) != 1 {
		t.Fatalf("unexpected forwarded request: %+v", q)
	}
	if w.Header().Get("Vandra-Node") != hex.EncodeToString(id.Keypair.Public[:]) || w.Header().Get("Vandra-Network") != hex.EncodeToString(id.Network[:]) {
		t.Fatal("Node did not supply handshake target")
	}
	for _, bad := range []struct {
		method, body string
		status       int
	}{{"DELETE", "", 405}, {"POST", strings.Repeat("x", admission.MaxHTTPBody+1), 413}} {
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, request(bad.method, bad.body))
		if w.Code != bad.status {
			t.Fatalf("request limit: %d", w.Code)
		}
	}
	started, release := make(chan struct{}), make(chan struct{})
	r := request("POST", "")
	r.Body = &heldHTTPBody{started: started, release: release}
	done := make(chan struct{})
	go func() { defer close(done); mux.ServeHTTP(httptest.NewRecorder(), r) }()
	<-started
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, request("GET", ""))
	close(release)
	<-done
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal("concurrent HTTP request was queued")
	}
}

type heldHTTPBody struct{ started, release chan struct{} }

func (b *heldHTTPBody) Read([]byte) (int, error) { close(b.started); <-b.release; return 0, io.EOF }
func (*heldHTTPBody) Close() error               { return nil }
