//go:build !windows

package agentprocess

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// maxListing bounds what ps lists that is read: some thousands of
// processes.
const maxListing = 4 << 20

// Measure sums the process tree of each of roots, as ps lists them now.
func Measure(ctx context.Context, roots []int) (map[int]Usage, error) {
	if len(roots) == 0 {
		return map[int]Usage{}, nil
	}
	procs, err := list(ctx)
	if err != nil {
		return nil, err
	}
	return trees(procs, roots), nil
}

// list is every process, as ps lists them now.
func list(ctx context.Context) ([]listed, error) {
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,rss=,lstart=")
	// lstart is in the C locale's words, in local time.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("agentprocess: ps: %w", err)
	}
	procs := parseListing(io.LimitReader(out, maxListing), time.Local)
	_, _ = io.Copy(io.Discard, out)
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("agentprocess: ps: %w", err)
	}
	return procs, nil
}

// parseListing reads ps's lines of pid, parent, group, resident KiB and
// start, skipping any it cannot read.
func parseListing(r io.Reader, loc *time.Location) []listed {
	var procs []listed
	sc := bufio.NewScanner(r)
	for len(procs) < maxListed && sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 9 {
			continue
		}
		var n [4]int
		ok := true
		for i := range n {
			v, err := strconv.Atoi(f[i])
			ok = ok && err == nil && v >= 0
			n[i] = v
		}
		started, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(f[4:9], " "), loc)
		if !ok || err != nil {
			continue
		}
		procs = append(procs, listed{pid: n[0], parent: n[1], group: n[2], rss: uint64(n[3]) << 10, started: started})
	}
	return procs
}
