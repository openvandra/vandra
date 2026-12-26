package exit

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const offerPrefix = "vandra-exit:"

// MaxOfferCode bounds an offer code's encoded text, past its prefix; the
// web client takes the same.
const MaxOfferCode = 32768

// EncodeOffer is the code a lender hands a borrower: the offer and its
// invitation's private key.
func EncodeOffer(add *apppb.AddExit) (string, error) {
	b, err := proto.Marshal(add)
	return offerPrefix + base64.RawURLEncoding.EncodeToString(b), err
}

// DecodeOffer reads a code EncodeOffer made, with or without its prefix.
// Its errors never repeat the code, which holds a secret.
func DecodeOffer(code string) (*apppb.AddExit, error) {
	value := strings.TrimPrefix(strings.TrimSpace(code), offerPrefix)
	bad := errors.New("invalid Exit offer")
	if value == "" || len(value) > MaxOfferCode || strings.ContainsFunc(value, func(r rune) bool {
		return r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) {
		return nil, bad
	}
	b, err := base64.RawURLEncoding.DecodeString(value)
	add := &apppb.AddExit{}
	if err != nil || proto.Unmarshal(b, add) != nil {
		return nil, bad
	}
	return add, nil
}
