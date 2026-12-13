package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"math/big"
	"strings"
)

// A personal access token reads "vandra_", then 54 base62 characters,
// the 40 bytes of its id (8) and secret (32), then 6 base62 characters,
// the CRC-32 of all before them: tokens.proto says why.
const (
	tokenPrefix   = "vandra_"
	tokenIDBytes  = 8
	tokenBytes    = tokenIDBytes + 32
	tokenBodyLen  = 54
	tokenCheckLen = 6
	tokenLen      = len(tokenPrefix) + tokenBodyLen + tokenCheckLen
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// formatToken is the token of id and secret, 40 bytes together.
func formatToken(raw [tokenBytes]byte) string {
	body := tokenPrefix + toBase62(raw[:], tokenBodyLen)
	return body + toBase62(crc(body), tokenCheckLen)
}

// parseToken is the id of token, as tokens are kept by, if token is one
// in form and checksum; what it proves, its hash tells.
func parseToken(token string) (string, bool) {
	if len(token) != tokenLen || !strings.HasPrefix(token, tokenPrefix) {
		return "", false
	}
	body, check := token[:len(token)-tokenCheckLen], token[len(token)-tokenCheckLen:]
	raw, ok := fromBase62(body[len(tokenPrefix):], tokenBytes)
	if !ok || toBase62(crc(body), tokenCheckLen) != check {
		return "", false
	}
	return hex.EncodeToString(raw[:tokenIDBytes]), true
}

// tokenHash is what the Node keeps to know token by.
func tokenHash(token string) [32]byte { return sha256.Sum256([]byte(token)) }

func validTokenID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == tokenIDBytes && id == strings.ToLower(id)
}

func crc(s string) []byte {
	return big.NewInt(int64(crc32.ChecksumIEEE([]byte(s)))).Bytes()
}

// toBase62 is b, a big-endian number, in n base62 digits, zero-padded.
func toBase62(b []byte, n int) string {
	v := new(big.Int).SetBytes(b)
	out := make([]byte, n)
	sixtyTwo, d := big.NewInt(62), new(big.Int)
	for i := n - 1; i >= 0; i-- {
		v.DivMod(v, sixtyTwo, d)
		out[i] = base62[d.Int64()]
	}
	return string(out)
}

// fromBase62 is s as n big-endian bytes, if it is base62 and fits them.
func fromBase62(s string, n int) ([]byte, bool) {
	v, sixtyTwo := new(big.Int), big.NewInt(62)
	for i := range len(s) {
		d := strings.IndexByte(base62, s[i])
		if d < 0 {
			return nil, false
		}
		v.Mul(v, sixtyTwo).Add(v, big.NewInt(int64(d)))
	}
	if v.BitLen() > 8*n {
		return nil, false
	}
	return v.FillBytes(make([]byte, n)), true
}

// NewToken draws a token, and answers it with the id and hash token.create
// keeps it by: the token itself goes to its holder alone.
func NewToken() (token, id string, hash [32]byte, err error) {
	var raw [tokenBytes]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", hash, err
	}
	token = formatToken(raw)
	return token, hex.EncodeToString(raw[:tokenIDBytes]), tokenHash(token), nil
}
