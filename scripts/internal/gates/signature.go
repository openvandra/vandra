package gates

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/openvandra/vandra/internal/node/selfupdate"
)

// SignaturePath holds the release key's signature of the acceptance record:
// a record anyone with commit access could write is accepted only once the
// holder of the release key has signed it.
const SignaturePath = "gates/exit-protection.sig"

const acceptanceDomain = "vandra-exit-acceptance-v1\n"

var releaseKey = selfupdate.PublicKey

// AcceptanceStatement is what the release key signs for record.
func AcceptanceStatement(record []byte) []byte {
	return append([]byte(acceptanceDomain), record...)
}

func verifyAcceptance(record, signature []byte) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || !ed25519.Verify(releaseKey(), AcceptanceStatement(record), sig) {
		return errors.New("the Exit acceptance is not signed with the release key")
	}
	return nil
}
