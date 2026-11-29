// Package cloudflare deploys the Vandra relay Worker into a Cloudflare
// account through the Cloudflare REST API. Builds tagged relayworker embed
// the Worker that make relay-worker bundles into dist; others cannot deploy.
package cloudflare

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// ErrNoBundle is returned when this build does not carry the Worker.
var ErrNoBundle = errors.New("cloudflare: the relay Worker is not built into this binary")

// Embedded tells whether this build carries the Worker.
func Embedded() bool { return len(bundle) > 0 }

func version(module []byte) string {
	h := sha256.New()
	h.Write([]byte(compatibilityDate + "\n" + migrationTag + "\n"))
	h.Write(module)
	return hex.EncodeToString(h.Sum(nil)[:8])
}
