package node

import (
	"crypto/ecdh"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
)

func askAppKey(t *testing.T, dir string) (appKeyAnswer, keywire.Keypair) {
	t.Helper()
	line, err := Ask(dir, "app key")
	if err != nil {
		t.Fatal(err)
	}
	return decodeAppKey(t, line)
}

func decodeAppKey(t *testing.T, line string) (appKeyAnswer, keywire.Keypair) {
	t.Helper()
	if len(line)+1 > maxControlAnswer || strings.ContainsAny(line, "\r\n") {
		t.Fatal("app key answer is not one bounded line")
	}
	var answer appKeyAnswer
	if err := json.Unmarshal([]byte(line), &answer); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(answer.PKCS8)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := parsed.(*ecdh.PrivateKey)
	if !ok || key.Curve() != ecdh.X25519() {
		t.Fatal("answer is not an X25519 private key")
	}
	kp := keywire.Keypair{Private: [32]byte(key.Bytes()), Public: keywire.Key(key.PublicKey().Bytes())}
	if kp.Public.String() != answer.Public {
		t.Fatal("PKCS #8 does not match public key")
	}
	return answer, kp
}

func TestAppKeyControlAdmitsRotatesAndRevokes(t *testing.T) {
	dir := shortDir(t)
	n := start(t, dir)
	answer, kp := askAppKey(t, dir)
	if answer.URL != "http://"+strings.TrimSuffix(strings.TrimPrefix(n.url, "ws://"), "ws") || answer.Node != n.key.String() || answer.Network != hex.EncodeToString(n.network[:]) {
		t.Fatal("wrong connection details")
	}
	c := memberClient(t, n.network, kp, nodeRoster(t, dir))
	if err := c.Connect(ctx(t), n.url, n.key); err != nil {
		t.Fatalf("app key refused: %v", err)
	}
	live := connOf(t, c)
	// Regenerating the file must replace admission and close the old key.
	path := dir + "/app-device.json"
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	changed, err := loadAppKey(path)
	if err != nil {
		t.Fatal(err)
	}
	_, replacement := askAppKey(t, dir)
	if replacement != changed {
		t.Fatal("request did not use the changed key file")
	}
	if replacement.Public == kp.Public {
		t.Fatal("regenerated key unchanged")
	}
	select {
	case <-live.Done():
	case <-ctx(t).Done():
		t.Fatal("rotated app connection remained open")
	}
	if err := c.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("rotated key still admitted")
	}
	if _, err := Ask(dir, "revoke "+replacement.Public.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("revoked app key file remains")
	}
	_, fresh := askAppKey(t, dir)
	if err := client(t, n.network, replacement).Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("revoked key readmitted")
	}
	if err := client(t, n.network, fresh).Connect(ctx(t), n.url, n.key); err != nil {
		t.Fatalf("fresh app key refused: %v", err)
	}
}
