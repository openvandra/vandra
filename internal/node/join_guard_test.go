package node

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestJoinForceGuard(t *testing.T) {
	for _, kind := range []keywire.GrantKind{keywire.GrantMember, keywire.GrantOwnerAdd, keywire.GrantRevoke} {
		t.Run(map[keywire.GrantKind]string{keywire.GrantMember: "member", keywire.GrantOwnerAdd: "owner", keywire.GrantRevoke: "revocation"}[kind], func(t *testing.T) {
			dir := t.TempDir()
			id, err := loadIdentity(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := guardJoin(JoinConfig{Dir: dir, Out: io.Discard}); err != nil {
				t.Fatalf("fresh identity refused: %v", err)
			}
			grant := keywire.Grant{Kind: kind, Noise: keywire.Key{2}, Signing: keywire.NewSigner([32]byte{2}).Public(), Name: "Existing", Expires: time.Now().Add(time.Hour)}
			if err := id.Roster.Grant(id.Signer, grant); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(filepath.Join(dir, "roster.json"))
			if err := guardJoin(JoinConfig{Dir: dir, Out: io.Discard}); err == nil || !strings.Contains(err.Error(), "--force") {
				t.Fatalf("guard: %v", err)
			}
			after, _ := os.ReadFile(filepath.Join(dir, "roster.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("refusal changed roster")
			}
			var out bytes.Buffer
			if err := guardJoin(JoinConfig{Dir: dir, Force: true, Out: &out}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Discarding network ") || !strings.Contains(out.String(), "devices,") || !strings.Contains(out.String(), "owners.") {
				t.Fatalf("discard report: %q", out.String())
			}
		})
	}
}

func TestJoinNameValidation(t *testing.T) {
	link := syntheticInvite().String()
	for _, name := range []string{"Node\n", strings.Repeat("a", 65), strings.Repeat("é", 33), "\xff"} {
		dir := filepath.Join(t.TempDir(), "missing")
		if err := Join(context.Background(), JoinConfig{Dir: dir, Name: name}, link); err == nil || !strings.Contains(err.Error(), "name must") {
			t.Fatalf("name %q: %v", name, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("invalid name wrote state")
		}
	}
}
