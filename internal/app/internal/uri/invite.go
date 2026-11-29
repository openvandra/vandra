package uri

// Invite is an invite link: to pair a device with a Node, or have a Node
// join the Network. Without a secret it knocks.
type Invite struct {
	Network Network
	ID      ID
	// Key is the inviting Node's public key.
	Key       [32]byte
	Secret    [32]byte
	HasSecret bool
	// At is where the Node's page is, as http(s)://host[:port]; "" if the
	// link does not say.
	At string
	// Via is a relay that reaches the Node, whose id there is Relay; ""
	// if none.
	Via   string
	Relay ID
	// Open is a session to open once let in, if HasOpen.
	Open    ID
	HasOpen bool
}

// parseInvite reads an invite's fragment.
func parseInvite(net Network, id ID, f fragment) (Invite, error) {
	inv := Invite{Network: net, ID: id}
	key, err := ParseNetwork(f["key"])
	if err != nil || key == (Network{}) {
		return Invite{}, ErrInvalid
	}
	inv.Key = key
	if s, ok := f["secret"]; ok {
		secret, err := ParseNetwork(s)
		if err != nil {
			return Invite{}, ErrInvalid
		}
		inv.Secret, inv.HasSecret = secret, true
	}
	if at, ok := f["at"]; ok {
		if len(at) > maxAddress || !baseURL.MatchString(at) {
			return Invite{}, ErrInvalid
		}
		inv.At = at
	}
	via, hasVia := f["via"]
	relay, hasRelay := f["relay"]
	if hasVia != hasRelay {
		return Invite{}, ErrInvalid
	}
	if hasVia {
		if len(via) > maxAddress || !relayURL.MatchString(via) {
			return Invite{}, ErrInvalid
		}
		if inv.Relay, err = ParseID(relay); err != nil {
			return Invite{}, ErrInvalid
		}
		inv.Via = via
	}
	if open, ok := f["open"]; ok {
		if inv.Open, err = ParseID(open); err != nil {
			return Invite{}, ErrInvalid
		}
		inv.HasOpen = true
	}
	return inv, nil
}

func (inv Invite) String() string {
	pairs := []pair{{"key", Network(inv.Key).String()}}
	if inv.HasSecret {
		pairs = append(pairs, pair{"secret", Network(inv.Secret).String()})
	}
	pairs = append(pairs, pair{"at", inv.At})
	if inv.Via != "" {
		pairs = append(pairs, pair{"via", inv.Via}, pair{"relay", inv.Relay.String()})
	}
	if inv.HasOpen {
		pairs = append(pairs, pair{"open", inv.Open.String()})
	}
	return scheme + "networks/" + inv.Network.String() + "/invites/" + inv.ID.String() + formatFragment(pairs...)
}
