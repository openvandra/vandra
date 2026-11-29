package node

import (
	"net/netip"
	"slices"
	"testing"
)

func TestLANAddressLimit(t *testing.T) {
	m, n := testLANManager(t, t.TempDir(), nil)
	n.addresses = nil
	for i := range maxLANAddresses + 1 {
		n.addresses = append(n.addresses, netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}))
	}
	info, err := m.SetLAN(true)
	if err != nil || !info.Enabled || len(info.URLs) != maxLANAddresses || len(n.requested) != maxLANAddresses {
		t.Fatalf("address limit: %d URLs, %d binds, %v", len(info.URLs), len(n.requested), err)
	}
	if slices.Contains(info.URLs, "http://10.0.0.63:7878/") {
		t.Fatal("served an address beyond the limit")
	}
}
