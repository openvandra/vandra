package selfupdate

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestCheckOffersNewerSignedRelease(t *testing.T) {
	s := newReleaseServer(t, []byte("release"))
	r, ok, err := s.updater("linux-amd64", "").Check(t.Context())
	if err != nil || !ok || r.Version != "1.2.3" || r.Built != 100 || r.File.Size != 7 {
		t.Fatalf("Check = %+v, %v, %v", r, ok, err)
	}
	if _, ok, err := s.updater("freebsd-amd64", "").Check(t.Context()); ok || err != nil {
		t.Fatalf("Check for a platform without a file = %v, %v", ok, err)
	}
}

func TestCheckRejectsBadSignature(t *testing.T) {
	s := newReleaseServer(t, []byte("release"))
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.publish(100, other)
	if _, ok, err := s.updater("linux-amd64", "").Check(t.Context()); ok || err == nil {
		t.Fatalf("Check of a manifest signed by another key = %v, %v", ok, err)
	}
	tampered := []byte(`{"manifest":"e30=","signature":"AAAA"}`)
	s.envelope.Store(&tampered)
	if _, ok, err := s.updater("linux-amd64", "").Check(t.Context()); ok || err == nil {
		t.Fatalf("Check of an unsigned manifest = %v, %v", ok, err)
	}
}

func TestCheckIgnoresReleaseNotNewer(t *testing.T) {
	s := newReleaseServer(t, []byte("release"))
	for _, built := range []int64{49, 50} {
		s.publish(built, s.key)
		if _, ok, err := s.updater("linux-amd64", "").Check(t.Context()); ok || err != nil {
			t.Fatalf("Check of a release built at %d by a build of 50 = %v, %v", built, ok, err)
		}
	}
}

func TestDevelopmentBuildNeverChecks(t *testing.T) {
	s := newReleaseServer(t, []byte("release"))
	u := s.updater("linux-amd64", "")
	u.Built = 0
	if _, ok, err := u.Check(t.Context()); ok || err != nil || s.asked.Load() != 0 {
		t.Fatalf("Check by a development build = %v, %v after %d requests", ok, err, s.asked.Load())
	}
	if u.Unsupported() == "" {
		t.Fatal("a development build may install releases")
	}
}
