package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"

	"github.com/openvandra/vandra/internal/apppb"
)

// Providers can rotate a key in place. Compare bounded local fingerprints
// when loading the provider file, even when the path has not changed.
func (e *exitEngines) replaceProviders(entries []exitProvider) error {
	sources := map[string]string{}
	for _, entry := range entries {
		p := entry.Provider
		if p.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
			continue
		}
		f, err := openExitProviderFile(p.SecretFile, true)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, 8193))
		_ = f.Close()
		if err != nil {
			return err
		}
		if n == 0 || n > 8192 {
			return errors.New("invalid Exit account key size")
		}
		sources[p.ID] = hex.EncodeToString(h.Sum(nil))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.database != nil && (e.providerSources == nil || !maps.Equal(e.providerSources, sources)) {
		if err := e.database.BindPlans(false, sources); err != nil {
			return err
		}
		e.providerSources = sources
	}
	e.providers = entries
	return nil
}
