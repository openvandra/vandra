package node

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

const originPurpose = "vandra.oidc.origin"

type enrollmentAdvertisement struct {
	Origin    string   `json:"origin"`
	Statement []byte   `json:"statement"`
	Proof     [][]byte `json:"proof"`
}

func originDigest(challenge, origin string) [32]byte {
	return sha256.Sum256([]byte(challenge + "\n" + origin))
}

func (id identity) advertiseEnrollment(challenge, rawOrigin string) *enrollmentAdvertisement {
	origin := enrollmentOrigin(rawOrigin)
	if origin == "" || len(challenge) != 43 {
		return nil
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(challenge); err != nil {
		return nil
	}
	digest := originDigest(challenge, origin)
	st, err := keywire.SignStatement(id.Signer, id.Network, originPurpose, digest[:], app.Domain)
	if err != nil {
		return nil
	}
	raw, err := st.Bytes()
	if err != nil {
		return nil
	}
	return &enrollmentAdvertisement{origin, raw, id.Roster.SignerProof(st.Signer)}
}

func (ad enrollmentAdvertisement) verify(invite joinInvite, challenge string) (string, error) {
	invalid := errors.New("node: cannot verify the OIDC origin against the invite")
	st, err := keywire.ParseStatement(ad.Statement)
	digest := originDigest(challenge, ad.Origin)
	if err != nil || enrollmentOrigin(ad.Origin) == "" || !bytes.Equal(st.Data, digest[:]) {
		return "", invalid
	}
	peer, err := keywire.VerifyStatementProof(app.Domain, invite.network, st, originPurpose, ad.Proof, time.Now())
	if err != nil || peer.Role != keywire.RoleOwner || peer.Key != invite.remote {
		return "", invalid
	}
	return ad.Origin, nil
}
