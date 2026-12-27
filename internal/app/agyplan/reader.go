package agyplan

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// every is how often agy is asked at most; after a failure, backoff.
	every   = 5 * time.Minute
	backoff = 15 * time.Minute
	// unknownBackoff holds off an agy of no known version that failed:
	// it may well be one older than its usage command.
	unknownBackoff = time.Hour
	// runFor bounds one run of agy.
	runFor = 15 * time.Second
	// spentEnough is how much of the plan turns use, in weighted tokens,
	// before it is read again after one.
	spentEnough = 50_000
)

// since is the first agy with "agy usage --json".
var since = []int{1, 5, 22}

var errOld = errors.New("agy is older than its usage command")

// Reader reads agy's plan, one run at a time, at most every so often.
type Reader struct {
	// Path is agy's program and Version its version as the Node found it;
	// one known to be older than its usage command is not run. A Node
	// that only locates agy knows no version: that agy is tried, and
	// held off longer when it fails.
	Path, Version string
	// Dir is where agy runs; Env its environment, nil the plugin's.
	Dir string
	Env []string
	// Skip says agy signs in where it has no plan, as with an API key.
	Skip func() bool

	mu      sync.Mutex
	running bool
	// stop ends the read under way, done closed once it has; closed says
	// Close was called and no read is to start.
	stop   context.CancelFunc
	done   chan struct{}
	closed bool
	next   time.Time
	// spent is what turns used since the last read, weighted as the plan
	// counts it.
	spent   int64
	logged  map[error]bool
	timeout time.Duration
}

// Spent counts what a turn used: its input, output and thinking, and what
// it read from the cache at a tenth, as the plan's cost follows them.
func (r *Reader) Spent(input, output, thought, cacheRead int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.spent += max(0, input) + max(0, output) + max(0, thought) + max(0, cacheRead)/10
}

// PlanLimits runs "agy usage --json" when it is due and no run is under
// way, and returns its windows; nothing when it is not due, or when agy
// says none, which holds it off for longer. Asked after a turn, it is due
// only once turns have used enough since the last read, so an idle agy is
// never read; asked by a person, once the last read is old enough.
func (r *Reader) PlanLimits(ctx context.Context, afterTurn bool, extraFiles ...*os.File) ([]*apppb.LimitWindow, error) {
	if known(r.Version) && !supported(r.Version) {
		r.fail(errOld, 0)
		return nil, nil
	}
	if r.Skip != nil && r.Skip() {
		return nil, nil
	}
	r.mu.Lock()
	if r.closed || r.running || time.Now().Before(r.next) || afterTurn && r.spent < spentEnough {
		r.mu.Unlock()
		return nil, nil
	}
	spent := r.spent
	r.running, r.spent = true, 0
	timeout := r.timeout
	stoppable, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	r.stop, r.done = stop, done
	r.mu.Unlock()
	if timeout == 0 {
		timeout = runFor
	}
	read, cancel := context.WithTimeout(stoppable, timeout)
	b, err := run(read, r.Path, r.Dir, r.Env, extraFiles)
	cancel()
	stop()
	close(done)
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if err != nil && (ctx.Err() != nil || closed) {
		// Whoever asked went away, or the plugin is ending: that says
		// nothing of agy, which may be asked again at once, with what
		// turns used still counted.
		r.mu.Lock()
		r.running = false
		r.spent += spent
		r.mu.Unlock()
		return nil, context.Cause(stoppable)
	}
	var windows []*apppb.LimitWindow
	if err == nil {
		windows, err = parse(b)
	}
	if err != nil {
		wait := backoff
		if !known(r.Version) {
			wait = unknownBackoff
		}
		r.fail(err, wait)
		return nil, errors.New("agy plan collection failed")
	}
	r.mu.Lock()
	r.running, r.next = false, time.Now().Add(every)
	r.mu.Unlock()
	return windows, nil
}

// Close ends a read under way, agy with what it started, waiting a little
// for it to go, and starts no more: the plugin is ending, and an agy left
// running would outlive it.
func (r *Reader) Close() {
	r.mu.Lock()
	r.closed = true
	stop, done := r.stop, r.done
	r.mu.Unlock()
	if stop == nil {
		return
	}
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// fail ends a run that read nothing, holding the next off for wait, and
// logs why once for each reason.
func (r *Reader) fail(err error, wait time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if wait > 0 {
		r.running, r.next = false, time.Now().Add(wait)
	}
	if r.logged[err] {
		return
	}
	if r.logged == nil {
		r.logged = map[error]bool{}
	}
	r.logged[err] = true
	slog.Info("agy plan not read", "reason", err.Error())
}

// supported says whether agy of version v has its usage command.
// known says whether v is a version at all, as "1.5.25" or "v1.5".
func known(v string) bool {
	_, err := strconv.Atoi(strings.Split(strings.TrimPrefix(v, "v"), ".")[0])
	return err == nil
}

func supported(v string) bool {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) < len(since) {
		return false
	}
	for i, want := range since {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return false
		}
		if n != want {
			return n > want
		}
	}
	return true
}
