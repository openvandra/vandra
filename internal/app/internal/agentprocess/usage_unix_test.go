//go:build !windows

package agentprocess

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A tree holds the agent, what descends from it and what its group kept
// after a parent left; not another tree's, nor a process whose parent's id
// was taken over by the agent after it started.
func TestTreesSumTheAgentAndWhatItStarted(t *testing.T) {
	listing := strings.Join([]string{
		"  100     1   100  1000 Tue Nov 24 18:44:31 2026",
		"  101   100   100   200 Tue Nov 24 18:45:00 2026",
		"  102   101   102    30 Tue Nov 24 18:46:00 2026", // a shell in a group of its own
		"  103     1   100     4 Tue Nov 24 18:47:00 2026", // left by a parent since gone
		"  104   100   104   500 Tue Nov 24 18:00:00 2026", // older than pid 100
		"  200     1   200  9000 Tue Nov 24 18:44:31 2026",
		"garbage line",
	}, "\n")
	procs := parseListing(strings.NewReader(listing), time.UTC)
	got := trees(procs, []int{100, 300})
	u, ok := got[100]
	if !ok || u.Processes != 4 || u.RSS != (1000+200+30+4)<<10 {
		t.Fatalf("tree %+v", u)
	}
	if want := time.Date(2026, 11, 24, 18, 44, 31, 0, time.UTC); !u.Started.Equal(want) {
		t.Fatalf("started %v", u.Started)
	}
	if _, ok := got[300]; ok {
		t.Fatal("measured a process not listed")
	}
}

func TestMeasureSeesThisProcess(t *testing.T) {
	got, err := Measure(context.Background(), []int{os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	u := got[os.Getpid()]
	if u.RSS == 0 || u.Processes == 0 || time.Since(u.Started) > time.Hour || time.Since(u.Started) < 0 {
		t.Fatalf("measured %+v", u)
	}
}
