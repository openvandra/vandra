package plugin

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
)

// validPublisher reports whether p is "ed25519:" and a public key in
// standard base64.
func validPublisher(p string) bool {
	key, ok := strings.CutPrefix(p, "ed25519:")
	if !ok {
		return false
	}
	b, err := base64.StdEncoding.Strict().DecodeString(key)
	return err == nil && len(b) == ed25519.PublicKeySize
}
