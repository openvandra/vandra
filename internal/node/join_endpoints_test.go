package node

import (
	"slices"
	"strings"
	"testing"
)

// A Node joining right after the inviter starts must still learn where to
// dial it, before the inviter's debounced publication.
func TestJoinPullsInviterEndpoints(t *testing.T) {
	dir := shortDir(t)
	if err := AddEndpoint(dir, "wss://inviter.test/ws"); err != nil {
		t.Fatal(err)
	}
	n := start(t, dir)
	joinedDir := shortDir(t)
	out := &syncBuffer{}
	result := make(chan error, 1)
	inv := inviteOf(n)
	link := inv.Twin(inv.At)
	joinCtx := ctx(t)
	go func() { result <- Join(joinCtx, JoinConfig{Dir: joinedDir, Name: "Joined Node", Out: out}, link) }()
	var code string
	eventually(t, func() bool {
		_, rest, ok := strings.Cut(out.String(), "Code: ")
		code, _, _ = strings.Cut(rest, ".")
		return ok && len(code) == 6
	})
	answerCode(t, dir, code, true)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	joined, err := loadIdentity(joinedDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range joined.Roster.Owners() {
		if owner.NoiseKey == n.key {
			if !slices.Equal(owner.Endpoints, []string{"wss://inviter.test/ws"}) {
				t.Fatalf("inviter endpoints: %q", owner.Endpoints)
			}
			return
		}
	}
	t.Fatal("inviter missing from the joined roster")
}
