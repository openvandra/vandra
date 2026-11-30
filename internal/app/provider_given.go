package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// givenKeys is the folder of Secrets holding the copies of endpoints' keys
// agents read, one for each target and key saved together.
const givenKeys = "given"

// giveKey has out, endpoint p as an agent reaches it, read its key from a
// copy of the key p was saved with, named for p's target and that key: it
// never changes under an agent that has the target, as the key a save
// replaces would. p must have been read in the update giveKey runs in,
// which no save can come between.
func (a *App) giveKey(out *Provider, p *apppb.Provider) error {
	if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
		return nil
	}
	secret, err := os.ReadFile(a.secretFile(p.GetId()))
	if err != nil {
		return err
	}
	target, err := proto.MarshalOptions{Deterministic: true}.Marshal(p.GetTarget())
	if err != nil {
		return err
	}
	h := sha256.New()
	h.Write(target)
	h.Write([]byte{0})
	h.Write(secret)
	dir := filepath.Join(a.Secrets, givenKeys)
	out.SecretFile = filepath.Join(dir, p.GetId()+"."+hex.EncodeToString(h.Sum(nil)[:16]))
	if _, err := os.Stat(out.SecretFile); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeFile(dir, out.SecretFile, secret)
}

// forgetGivenKeys removes the copies of provider id's key agents were
// given, as its target or key changes or it is removed: an agent still
// holding one is refused rather than sent elsewhere.
func (a *App) forgetGivenKeys(id string) error {
	paths, _ := filepath.Glob(filepath.Join(a.Secrets, givenKeys, id+".*"))
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
