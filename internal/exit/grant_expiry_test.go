package exit

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

// A grant with no end is admitted with none; revoking ends it all the
// same, and one past its end is refused and cannot be extended.
func TestGrantExpiryAdmission(t *testing.T) {
	h, err := OpenHost(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller := [32]byte{7}
	grantee := keywire.Grantee{ID: caller, Anonymous: true}
	add := func(id byte, expires int64) [16]byte {
		g := &apppb.ExitGrant{Id: make([]byte, 16), Label: hex.EncodeToString([]byte{id}), Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: expires, Caller: caller[:]}
		g.Id[0] = id
		h.records[hex.EncodeToString(g.Id)] = &hostGrant{Grant: g, Spent: true}
		return [16]byte(g.Id)
	}
	never := add(1, NoExpiry)
	if _, end, ok := h.Admit(never, grantee); !ok || !end.IsZero() {
		t.Fatalf("no-expiry grant: admitted %v, ends %v", ok, end)
	}
	ended := add(2, time.Now().Add(-time.Minute).UnixMilli())
	if _, _, ok := h.Admit(ended, grantee); ok {
		t.Fatal("an ended grant was admitted")
	}
	if err := h.SetExpiry(hex.EncodeToString(ended[:]), time.Time{}); err == nil {
		t.Fatal("an ended grant was extended")
	}
	soon := add(3, time.Now().Add(time.Hour).UnixMilli())
	if err := h.SetExpiry(hex.EncodeToString(soon[:]), time.Now().Add(400*24*time.Hour)); err == nil {
		t.Fatal("a grant was set past the longest lifetime")
	}
	if err := h.SetExpiry(hex.EncodeToString(soon[:]), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, end, ok := h.Admit(soon, grantee); !ok || !end.IsZero() {
		t.Fatalf("extended grant: admitted %v, ends %v", ok, end)
	}
	if err := h.Revoke(hex.EncodeToString(soon[:])); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := h.Admit(soon, grantee); ok {
		t.Fatal("a revoked grant with no expiry was admitted")
	}
	if err := h.SetExpiry(hex.EncodeToString(soon[:]), time.Time{}); err == nil {
		t.Fatal("a revoked grant was extended")
	}
}
