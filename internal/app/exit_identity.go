package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	keywire "github.com/openvandra/keywire/go"
)

// Only the caller holds this grant's private key. Purpose separation keeps
// session and native conversation identifiers unrelated, even if equal.
// The remaining turn fields and seed record are model content; the seed
// envelope contains only the agent name and completeness flag. Seed errors
// stay local: exchangeBridge closes the channel without sending their text.
func exitConversation(kp keywire.Keypair, purpose, id string) string {
	if id == "" {
		return ""
	}
	m := hmac.New(sha256.New, kp.Private[:])
	_, _ = m.Write([]byte("vandra.exit.identity.v1\x00" + purpose + "\x00" + id))
	return hex.EncodeToString(m.Sum(nil))
}
