package node

import (
	"bytes"
	"crypto/ecdh"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"

	"github.com/openvandra/keywire/go"
)

const maxAppKeyFile = 1024

type appKeyFile struct {
	Private string `json:"private"`
}

type appKeyAnswer struct {
	PKCS8   string   `json:"pkcs8"`
	Public  string   `json:"public"`
	Network string   `json:"network"`
	Node    string   `json:"node"`
	URL     string   `json:"url"`
	Records [][]byte `json:"records"`
}

func readAppKey(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxAppKeyFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxAppKeyFile {
		return nil, errors.New("node: app device key file is too large")
	}
	return b, nil
}

func loadAppKey(path string) (keywire.Keypair, error) {
	b, err := readAppKey(path)
	if errors.Is(err, fs.ErrNotExist) {
		kp, err := keywire.GenerateKeypair()
		if err != nil {
			return keywire.Keypair{}, err
		}
		b, _ := json.Marshal(appKeyFile{Private: hex.EncodeToString(kp.Private[:])})
		return kp, writeFile(path, b)
	}
	if err != nil {
		return keywire.Keypair{}, err
	}
	var f appKeyFile
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&f); err != nil || decoder.More() {
		return keywire.Keypair{}, errors.New("node: malformed app device key file")
	}
	raw, err := hex.DecodeString(f.Private)
	if err != nil || len(raw) != 32 {
		return keywire.Keypair{}, errors.New("node: malformed app device private key")
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return keywire.Keypair{}, err
	}
	return keywire.Keypair{Private: [32]byte(raw), Public: keywire.Key(key.PublicKey().Bytes())}, nil
}

// appDeviceName is what each Node names its desktop app's key, so that the
// apps of the other Nodes in its Network are known for what they are.
const appDeviceName = "Vandra app"

func (d *devices) appKey(id identity, url string, log *slog.Logger) (string, error) {
	changed := false
	defer func() {
		if changed {
			d.changed()
		}
	}()
	d.appMu.Lock()
	defer d.appMu.Unlock()
	kp, err := loadAppKey(d.appPath)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	previous := d.app
	recorded := previous == kp.Public
	d.mu.Unlock()
	changed, err = d.grantMember(kp.Public, appDeviceName, osMeta(nodeOS()))
	if err != nil {
		return "", err
	}
	if changed {
		role, _, admitted := d.roster.Admit(kp.Public)
		if !admitted || role != keywire.RoleMember {
			return "", errors.New("node: app key is not admitted")
		}
	}
	if previous != (keywire.Key{}) && previous != kp.Public {
		if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantRevoke, Noise: previous}); err != nil {
			return "", err
		}
	}
	if err := d.endpoints.setApp(kp.Public); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.app = kp.Public
	d.mu.Unlock()
	if !recorded {
		log.Info("app device key made", "key", kp.Public.String())
		changed = true
	}
	key, err := ecdh.X25519().NewPrivateKey(kp.Private[:])
	if err != nil {
		return "", err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(appKeyAnswer{
		PKCS8: base64.StdEncoding.EncodeToString(pkcs8), Public: kp.Public.String(),
		Network: hex.EncodeToString(id.Network[:]), Node: id.Keypair.Public.String(), URL: url,
		Records: d.roster.Records(),
	})
	if len(b) > maxRosterFile {
		return "", errors.New("node: app device answer is too large")
	}
	return string(b), err
}
