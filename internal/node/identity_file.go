package node

import (
	"crypto/ecdh"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

type identityFile struct {
	Signing string          `json:"signing"`
	Noise   string          `json:"noise"`
	Network string          `json:"network"`
	Private json.RawMessage `json:"private,omitempty"`
	Name    string          `json:"name,omitempty"`
}

// identityStore preserves Vandra's identity file, including application fields.
type identityStore struct {
	dir   string
	extra identityFile
	name  *string
}

func (s *identityStore) Load() (nodekit.Identity, bool, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, "identity.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nodekit.Identity{}, false, nil
	}
	if err != nil {
		return nodekit.Identity{}, false, err
	}
	id, err := decodeIdentity(s.dir, b)
	if err != nil {
		return nodekit.Identity{}, false, err
	}
	if err := json.Unmarshal(b, &s.extra); err != nil {
		return nodekit.Identity{}, false, err
	}
	seed, err := hex.DecodeString(s.extra.Signing)
	if err != nil {
		return nodekit.Identity{}, false, err
	}
	return nodekit.Identity{Keypair: id.Keypair, Seed: [32]byte(seed), Network: id.Network}, true, nil
}

func (s *identityStore) Save(id nodekit.Identity) error {
	f := s.extra
	existing, err := os.ReadFile(filepath.Join(s.dir, "identity.json"))
	if err == nil {
		if err := json.Unmarshal(existing, &f); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f.Signing = hex.EncodeToString(id.Seed[:])
	f.Noise = hex.EncodeToString(id.Keypair.Private[:])
	f.Network = hex.EncodeToString(id.Network[:])
	if s.name != nil {
		f.Name = *s.name
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.dir, "identity.json"), b)
}

func decodeIdentity(dir string, b []byte) (identity, error) {
	path := filepath.Join(dir, "identity.json")
	var f identityFile
	if err := json.Unmarshal(b, &f); err != nil {
		return identity{}, fmt.Errorf("node: %s: %w", path, err)
	}
	if len(f.Private) != 0 && f.Signing == "" {
		return identity{}, fmt.Errorf("node: %s is from an earlier version of Vandra; remove identity.json, devices.json and app-device.json in %s, start the Node again and pair your devices again", path, dir)
	}
	seed, err1 := hex.DecodeString(f.Signing)
	priv, err2 := hex.DecodeString(f.Noise)
	network, err3 := hex.DecodeString(f.Network)
	if err1 != nil || err2 != nil || err3 != nil || len(seed) != 32 || len(priv) != 32 || len(network) != 32 {
		return identity{}, fmt.Errorf("node: %s is malformed", path)
	}
	key, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return identity{}, err
	}
	if f.Name != "" && cleanNodeName(f.Name) != f.Name {
		return identity{}, fmt.Errorf("node: %s has an invalid name", path)
	}
	id := identity{Signer: keywire.NewSigner([32]byte(seed)), Network: keywire.NetworkID(network), Keypair: keywire.Keypair{Private: [32]byte(priv), Public: keywire.Key(key.PublicKey().Bytes())}, Name: f.Name}
	return id, nil
}
