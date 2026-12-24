package plugin

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// Generation is an instance's install generation: drawn anew at each
// install, re-install of a removed id and publisher key change, and
// carried by everything the instance holds or is owed, so nothing of an
// earlier install is taken for the current one.
type Generation [16]byte

// NewGeneration draws a random generation.
func NewGeneration() Generation {
	var g Generation
	_, _ = rand.Read(g[:])
	return g
}

func (g Generation) String() string { return hex.EncodeToString(g[:]) }

func (g Generation) MarshalText() ([]byte, error) { return []byte(g.String()), nil }

func (g *Generation) UnmarshalText(b []byte) error {
	if len(b) != 2*len(g) {
		return fmt.Errorf("generation: %d hex characters", 2*len(g))
	}
	_, err := hex.Decode(g[:], b)
	return err
}
