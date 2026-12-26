package node

import (
	"github.com/openvandra/vandra/internal/app"
)

// shareNetwork tells the application how other Networks see and reach this
// Node.
type shareNetwork struct{ id identity }

func (s shareNetwork) NetworkName() string {
	name, _ := s.id.Roster.NetworkName()
	return name
}

func (s shareNetwork) ShareReach() app.ShareReach {
	r := app.ShareReach{Network: s.id.Network, NodeKey: s.id.Keypair.Public}
	for _, o := range s.id.Roster.Owners() {
		if o.NoiseKey == s.id.Keypair.Public {
			r.Endpoints, r.Relays = o.Endpoints, o.Relays
		}
	}
	return r
}
