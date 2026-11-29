package selfupdate

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// releaseServer serves a signed manifest at /stable.json and a release
// file at /file.
type releaseServer struct {
	t   *testing.T
	srv *httptest.Server
	key ed25519.PrivateKey
	// envelope and file are what it serves; body, when set, is served at
	// /file in place of file.
	envelope atomic.Pointer[[]byte]
	file     []byte
	body     []byte
	asked    atomic.Int64
}

func newReleaseServer(t *testing.T, file []byte) *releaseServer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &releaseServer{t: t, key: key, file: file}
	mux := http.NewServeMux()
	mux.HandleFunc("/stable.json", func(w http.ResponseWriter, r *http.Request) {
		s.asked.Add(1)
		http.Redirect(w, r, "/assets/stable.json", http.StatusFound)
	})
	mux.HandleFunc("/assets/stable.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(*s.envelope.Load())
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, _ *http.Request) {
		if s.body != nil {
			_, _ = w.Write(s.body)
			return
		}
		_, _ = w.Write(s.file)
	})
	s.srv = httptest.NewTLSServer(mux)
	t.Cleanup(s.srv.Close)
	s.publish(100, s.key)
	return s
}

// publish signs a manifest of a release built at built, for every platform
// the tests use, with key.
func (s *releaseServer) publish(built int64, key ed25519.PrivateKey) {
	s.publishFile(built, key, s.fileEntry())
}

func (s *releaseServer) fileEntry() File {
	sum := sha256.Sum256(s.file)
	return File{URL: s.srv.URL + "/file", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(s.file))}
}

func (s *releaseServer) publishFile(built int64, key ed25519.PrivateKey, f File) {
	m, err := json.Marshal(manifest{Version: "1.2.3", Built: built, Notes: "https://example.invalid/notes",
		Files: map[string]File{"linux-amd64": f, "darwin-arm64": f, "windows-amd64": f, "windows-amd64-app": f}})
	if err != nil {
		s.t.Fatal(err)
	}
	b, err := json.Marshal(envelope{
		Manifest:  base64.StdEncoding.EncodeToString(m),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, m)),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.envelope.Store(&b)
}

// updater is one of a build stamped 50 on platform, trusting the server's
// key.
func (s *releaseServer) updater(platform, exe string) *Updater {
	return &Updater{
		Manifest: s.srv.URL + "/stable.json",
		Key:      s.key.Public().(ed25519.PublicKey),
		Client:   s.srv.Client(),
		Version:  "1.0.0",
		Built:    50,
		Platform: platform,
		Exe:      exe,
	}
}
