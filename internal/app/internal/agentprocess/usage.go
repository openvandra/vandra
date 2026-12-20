package agentprocess

import "time"

// maxListed bounds the processes listed to measure trees in.
const maxListed = 1 << 16

// Usage is what a process tree holds: the memory resident in all its
// processes, how many they are, and when its root started.
type Usage struct {
	RSS       uint64
	Footprint *uint64
	Processes int
	Started   time.Time
}

// listed is one process as the system lists it.
type listed struct {
	pid, parent int
	// group is its process group, where the system has them.
	group   int
	rss     uint64
	started time.Time
}

// descendants are the indexes in procs of roots and what descends from
// them by parents alone, each once.
func descendants(procs []listed, roots []int) []int {
	byPid := make(map[int]int, len(procs))
	children := map[int][]int{}
	for i, p := range procs {
		byPid[p.pid] = i
		if p.parent != p.pid {
			children[p.parent] = append(children[p.parent], i)
		}
	}
	seen := map[int]bool{}
	var out, queue []int
	for _, r := range roots {
		if i, ok := byPid[r]; ok && !seen[i] {
			seen[i] = true
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		out = append(out, i)
		for _, c := range children[procs[i].pid] {
			if !seen[c] {
				seen[c] = true
				queue = append(queue, c)
			}
		}
	}
	return out
}

// trees sums the tree of each of roots in procs: the root, what descends
// from it, and what is in its process group, as its holder makes it a
// group's leader, which keeps what was started and left by a process
// since gone. A root not listed has none. A process is never counted
// twice, nor one started before its parent, whose id the parent's took
// over after it ended.
func trees(procs []listed, roots []int) map[int]Usage {
	return measureTrees(procs, roots, footprint)
}

func measureTrees(procs []listed, roots []int, physical func(int) (uint64, bool)) map[int]Usage {
	byPid := make(map[int]listed, len(procs))
	children := map[int][]int{}
	members := map[int][]int{}
	for _, p := range procs {
		byPid[p.pid] = p
		if p.parent != p.pid {
			children[p.parent] = append(children[p.parent], p.pid)
		}
		if p.group != 0 && p.group != p.pid {
			members[p.group] = append(members[p.group], p.pid)
		}
	}
	out := map[int]Usage{}
	for _, root := range roots {
		r, ok := byPid[root]
		if !ok {
			continue
		}
		u := Usage{Started: r.started}
		var sum uint64
		complete := true
		seen := map[int]bool{root: true}
		queue := []int{root}
		for len(queue) > 0 {
			pid := queue[0]
			queue = queue[1:]
			p := byPid[pid]
			u.RSS += p.rss
			if complete {
				bytes, ok := physical(pid)
				complete = ok
				sum += bytes
			}
			u.Processes++
			next := children[pid]
			if pid == root {
				next = append(next, members[root]...)
			}
			for _, c := range next {
				cp := byPid[c]
				if seen[c] || !p.started.IsZero() && cp.started.Before(p.started) {
					continue
				}
				seen[c] = true
				queue = append(queue, c)
			}
		}
		if complete {
			u.Footprint = &sum
		}
		out[root] = u
	}
	return out
}
