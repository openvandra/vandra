package node

import (
	"reflect"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestMemberRenewalRequiresAdmission(t *testing.T) {
	for _, kind := range []string{"revoked", "expired", "unknown", "owner"} {
		t.Run(kind, func(t *testing.T) {
			d, err := loadTestDevices(t, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().Truncate(time.Millisecond)
			d.now = func() time.Time { return now }
			key := keywire.Key{7}
			if kind == "owner" {
				key = d.roster.Owners()[0].NoiseKey
			} else if kind != "unknown" {
				if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Phone", Expires: now.Add(time.Hour)}); err != nil {
					t.Fatal(err)
				}
				if kind == "revoked" {
					if _, err := d.revoke(key.String()); err != nil {
						t.Fatal(err)
					}
				} else {
					now = now.Add(2 * time.Hour)
				}
			}
			before := d.roster.Records()
			if err := d.seen(key); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, d.roster.Records()) {
				t.Fatal("renewed a key without member admission")
			}
		})
	}
}
