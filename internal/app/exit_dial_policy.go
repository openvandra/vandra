package app

import (
	"context"
	"encoding/json"
	"net/netip"

	"github.com/openvandra/keywire/go/dialpolicy"
	"github.com/openvandra/keywire/go/state"
)

func parseExitDialAddresses(addresses []string) ([]netip.AddrPort, error) {
	if len(addresses) > 16 {
		return nil, invalid("at most 16 Exit dial addresses are allowed")
	}
	parsed := make([]netip.AddrPort, 0, len(addresses))
	for _, address := range addresses {
		at, err := netip.ParseAddrPort(address)
		if err != nil || at.Port() == 0 || at.Addr().Zone() != "" || at.Addr().IsUnspecified() || at.Addr().IsMulticast() {
			return nil, invalid("Exit dial addresses must be IP:port pairs with a nonzero port")
		}
		parsed = append(parsed, netip.AddrPortFrom(at.Addr().Unmap(), at.Port()))
	}
	return parsed, nil
}

func exitDialContext(ctx context.Context, addresses []string) (context.Context, error) {
	parsed, err := parseExitDialAddresses(addresses)
	if err != nil {
		return nil, err
	}
	allowed := make(map[netip.AddrPort]bool, len(parsed))
	for _, at := range parsed {
		allowed[at] = true
	}
	// Offers and address refreshes are lender input, never evidence of LAN
	// locality. Only separately entered, exact destinations grant exceptions.
	return dialpolicy.WithPolicy(ctx, dialpolicy.Public(func(at netip.AddrPort) bool {
		return allowed[at]
	})), nil
}

func loadExitDialAddresses(tx state.Tx, id string) ([]string, error) {
	b, ok, err := tx.Get(sharePrivate, "exit-dial/"+id)
	if err != nil || !ok {
		return nil, err
	}
	var addresses []string
	err = json.Unmarshal(b, &addresses)
	return addresses, err
}

func saveExitDialAddresses(tx state.Tx, id string, addresses []string) error {
	// Keep these local: permission to reach one Node's loopback or LAN must
	// never become permission to reach the same address on another Node.
	b, err := json.Marshal(addresses)
	if err != nil {
		return err
	}
	return tx.Put(sharePrivate, "exit-dial/"+id, b)
}
