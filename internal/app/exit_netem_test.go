//go:build exitnetem

package app

import (
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Run only in the isolated network namespace created by test-exit-relays.sh.
func TestExitRelayNetem(t *testing.T) {
	previous := fixtureLife
	fixtureLife = 2 * time.Minute
	t.Cleanup(func() { fixtureLife = previous })
	tc := func(args string) {
		t.Helper()
		if out, err := exec.Command("tc", strings.Fields(args)...).CombinedOutput(); err != nil {
			t.Fatalf("tc %s: %s (%v)", args, out, err)
		}
	}
	testExitRelaySwitch(t, func(via string) {
		u, err := url.Parse(via)
		if err != nil {
			t.Fatal(err)
		}
		tc("qdisc add dev lo root handle 1: prio")
		tc("qdisc add dev lo parent 1:3 handle 30: netem delay 90ms 30ms loss 1%")
		tc("filter add dev lo protocol ip parent 1: prio 1 u32 match ip sport " + u.Port() + " 0xffff flowid 1:3")
	})
}
