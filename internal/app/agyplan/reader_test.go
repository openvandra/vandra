package agyplan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgy writes a program that stands in for agy: it counts its runs,
// sleeps for delay, then prints out and exits with code, only when asked
// for its usage as JSON.
func fakeAgy(t *testing.T, out string, code int, delay string) (string, func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agy is a shell script")
	}
	dir := t.TempDir()
	count, body := filepath.Join(dir, "runs"), filepath.Join(dir, "out.json")
	if err := os.WriteFile(body, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho $$ >> '" + count + "'\n" +
		`[ "$1 $2 $#" = "usage --json 2" ] || exit 9` + "\n" +
		"/bin/sleep " + delay + "\n/bin/cat '" + body + "'\nexit " + string(rune('0'+code)) + "\n"
	path := filepath.Join(dir, "agy")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, func() int {
		b, _ := os.ReadFile(count)
		return len(strings.Fields(string(b)))
	}
}

func TestReaderRunsAtMostOnceAnInterval(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
	got, _ := r.PlanLimits(t.Context(), false)
	if len(got) != 4 || runs() != 1 {
		t.Fatalf("first read: %d windows, %d runs", len(got), runs())
	}
	// Not due: nothing anew, and agy is not run.
	if got, _ := r.PlanLimits(t.Context(), false); got != nil || runs() != 1 {
		t.Fatalf("read before due: %v, %d runs", got, runs())
	}
	r.next = time.Time{}
	if got, _ := r.PlanLimits(t.Context(), false); len(got) != 4 || runs() != 2 {
		t.Fatalf("read when due: %v, %d runs", got, runs())
	}
}

func TestReaderRunsOneAtATime(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0.5")
	r := &Reader{Path: path, Version: "1.5.22", Dir: t.TempDir()}
	var wg sync.WaitGroup
	read := make(chan int, 4)
	for range 4 {
		wg.Go(func() {
			got, _ := r.PlanLimits(t.Context(), false)
			read <- len(got)
		})
	}
	wg.Wait()
	close(read)
	total := 0
	for n := range read {
		total += n
	}
	if runs() != 1 || total != 4 {
		t.Fatalf("%d runs, %d windows in all; want one run read once", runs(), total)
	}
}

func TestReaderBacksOffAfterAFailure(t *testing.T) {
	for name, c := range map[string]struct {
		out  string
		code int
	}{
		"exit":   {usageJSON, 1},
		"status": {`{"status":"ERROR"}`, 0},
		"shape":  {`not json`, 0},
	} {
		path, runs := fakeAgy(t, c.out, c.code, "0")
		r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
		for i := range 3 {
			if got, err := r.PlanLimits(t.Context(), false); got != nil || (err != nil) != (i == 0) {
				t.Fatalf("%s: got %v, %v", name, got, err)
			}
		}
		if runs() != 1 || time.Until(r.next) < backoff-time.Minute {
			t.Fatalf("%s: %d runs, next in %v", name, runs(), time.Until(r.next))
		}
	}
}

func TestReaderStopsAgyThatTakesTooLong(t *testing.T) {
	path, _ := fakeAgy(t, usageJSON, 0, "30")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir(), timeout: time.Second}
	start := time.Now()
	got, err := r.PlanLimits(t.Context(), false)
	if got != nil || err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("got %v, %v after %v", got, err, time.Since(start))
	}
	if r.running || time.Until(r.next) < backoff-time.Minute {
		t.Fatalf("a timed-out run did not back off: next in %v", time.Until(r.next))
	}
}

func TestReaderRunsOnlyAnAgyWithItsUsageCommand(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0")
	for _, v := range []string{"1.5.21", "1.4.99", "1.5"} {
		r := &Reader{Path: path, Version: v, Dir: t.TempDir()}
		if got, _ := r.PlanLimits(t.Context(), false); got != nil {
			t.Errorf("version %q read %v", v, got)
		}
	}
	signedInWithKey := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir(), Skip: func() bool { return true }}
	if got, _ := signedInWithKey.PlanLimits(t.Context(), false); got != nil {
		t.Errorf("an API key sign-in read %v", got)
	}
	if runs() != 0 {
		t.Fatalf("agy ran %d times", runs())
	}
	for _, v := range []string{"1.5.22", "v1.6.0", "1.10.0", "2.0.0"} {
		if !supported(v) {
			t.Errorf("version %q not supported", v)
		}
	}
	missing := &Reader{Path: filepath.Join(t.TempDir(), "agy"), Version: "1.5.25"}
	if got, err := missing.PlanLimits(context.Background(), false); got != nil || err == nil {
		t.Errorf("a missing agy read %v, %v", got, err)
	}
}

// A Node that only locates agy, as for its ACP mode, knows no version:
// that agy is read, and one that fails is held off longer.
func TestReaderTriesAnAgyOfNoKnownVersion(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0")
	for _, v := range []string{"", "unknown"} {
		r := &Reader{Path: path, Version: v, Dir: t.TempDir()}
		if got, err := r.PlanLimits(t.Context(), false); len(got) == 0 || err != nil {
			t.Errorf("version %q read %v, %v", v, got, err)
		}
	}
	if runs() != 2 {
		t.Fatalf("agy ran %d times", runs())
	}
	old, _ := fakeAgy(t, "unknown command", 1, "0")
	r := &Reader{Path: old, Dir: t.TempDir()}
	if got, _ := r.PlanLimits(t.Context(), false); got != nil {
		t.Fatalf("a failing agy read %v", got)
	}
	if time.Until(r.next) < unknownBackoff-time.Minute {
		t.Fatalf("a failing agy of no known version is held off only %v", time.Until(r.next))
	}
}

func TestReaderReadsAfterTurnsOnlyOnceTheyHaveUsedEnough(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
	// Idle: no turn has used anything, so a turn ending reads nothing.
	if got, _ := r.PlanLimits(t.Context(), true); got != nil || runs() != 0 {
		t.Fatalf("read while idle: %v, %d runs", got, runs())
	}
	// 20k + 20k is not enough; cache reads count at a tenth, so 90k of
	// them add 9k: 49k, still short.
	r.Spent(15_000, 4_000, 1_000, 0)
	r.Spent(10_000, 5_000, 5_000, 0)
	r.Spent(0, 0, 0, 90_000)
	if got, _ := r.PlanLimits(t.Context(), true); got != nil || runs() != 0 {
		t.Fatalf("read below the threshold: %v, %d runs", got, runs())
	}
	r.Spent(1_000, 0, 0, 0)
	if got, _ := r.PlanLimits(t.Context(), true); len(got) != 4 || runs() != 1 {
		t.Fatalf("read at the threshold: %v, %d runs", got, runs())
	}
	// The read starts the count again: due again by time, a turn ending
	// reads nothing until turns have used enough once more.
	r.next = time.Time{}
	r.Spent(49_999, 0, 0, 0)
	if got, _ := r.PlanLimits(t.Context(), true); got != nil || runs() != 1 {
		t.Fatalf("count not reset by the read: %v, %d runs", got, runs())
	}
	// Enough used but read too lately: held off, the count kept for later.
	r.Spent(1, 0, 0, 0)
	r.next = time.Now().Add(time.Minute)
	if got, _ := r.PlanLimits(t.Context(), true); got != nil || runs() != 1 {
		t.Fatalf("read before due: %v, %d runs", got, runs())
	}
	r.next = time.Time{}
	if got, _ := r.PlanLimits(t.Context(), true); len(got) != 4 || runs() != 2 {
		t.Fatalf("kept count not read once due: %v, %d runs", got, runs())
	}
}

func TestAPersonsAskResetsWhatTurnsUsed(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "0")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
	r.Spent(60_000, 0, 0, 0)
	if got, _ := r.PlanLimits(t.Context(), false); len(got) != 4 || runs() != 1 {
		t.Fatalf("asked: %v, %d runs", got, runs())
	}
	r.next = time.Time{}
	if got, _ := r.PlanLimits(t.Context(), true); got != nil || runs() != 1 {
		t.Fatalf("a turn ending read again what the ask had: %v, %d runs", got, runs())
	}
}

func TestACallerGoingAwayIsNotAgyFailing(t *testing.T) {
	path, _ := fakeAgy(t, usageJSON, 0, "30")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
	r.Spent(60_000, 0, 0, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if got, _ := r.PlanLimits(ctx, true); got != nil || time.Since(start) > 10*time.Second {
		t.Fatalf("got %v after %v", got, time.Since(start))
	}
	if r.running || !r.next.IsZero() || r.spent != 60_000 {
		t.Fatalf("a cancelled read held agy off: running %v, next in %v, spent %d", r.running, time.Until(r.next), r.spent)
	}
}
