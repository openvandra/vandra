// Package uri reads and writes vandra:// links, as LINKS.md beside it
// sets out: what a Network holds (Nodes, their sessions, threads,
// messages, agents and projects), invites, and relays.
package uri

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
)

// IDLen is the length of an ID's text: 128 bits in base32.
const IDLen = 26

// NetworkLen is the length of a Network's text: 256 bits in base32.
const NetworkLen = 52

var encoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var errID = errors.New("malformed id")

// ID names a Node, session, thread, message or project: 128 random bits.
type ID [16]byte

// NewID draws an ID.
func NewID() ID {
	var id ID
	_, _ = rand.Read(id[:])
	return id
}

func (id ID) String() string { return encoding.EncodeToString(id[:]) }

// ParseID reads an ID in its only form, as String writes it.
func ParseID(s string) (ID, error) {
	var id ID
	if len(s) != IDLen || decode(id[:], s) != nil {
		return ID{}, errID
	}
	return id, nil
}

// ValidID reports whether s is an ID in its only form.
func ValidID(s string) bool {
	_, err := ParseID(s)
	return err == nil
}

// Network names a Network: the 256-bit hash of its founding key.
type Network [32]byte

func (n Network) String() string { return encoding.EncodeToString(n[:]) }

// ParseNetwork reads a Network in its only form, as String writes it.
func ParseNetwork(s string) (Network, error) {
	var n Network
	if len(s) != NetworkLen || decode(n[:], s) != nil {
		return Network{}, errors.New("malformed network")
	}
	return n, nil
}

// decode fills dst from s, which must be the very text dst encodes to:
// lower case, without padding, its unused last bits zero.
func decode(dst []byte, s string) error {
	n, err := encoding.Decode(dst, []byte(s))
	if err != nil || n != len(dst) || encoding.EncodeToString(dst) != s {
		return errID
	}
	return nil
}
