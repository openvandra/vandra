package agentprocess

import (
	"slices"
	"testing"
)

// A tree by parents holds its roots and what descends from them, each
// once, however the roots overlap; parents that name each other, as when
// a parent's id was taken over by its child's child, end the walk rather
// than loop.
func TestDescendantsWalkParentsOnce(t *testing.T) {
	procs := []listed{
		{pid: 10, parent: 30}, // 30 took over the id of 10's parent
		{pid: 20, parent: 10},
		{pid: 30, parent: 20},
		{pid: 40, parent: 1},
		{pid: 50, parent: 20},
	}
	got := descendants(procs, []int{10, 20, 99})
	pids := make([]int, 0, len(got))
	for _, i := range got {
		pids = append(pids, procs[i].pid)
	}
	slices.Sort(pids)
	if !slices.Equal(pids, []int{10, 20, 30, 50}) {
		t.Fatalf("tree %v", pids)
	}
}

func TestTreeFootprintRequiresEveryProcess(t *testing.T) {
	procs := []listed{{pid: 1, rss: 10}, {pid: 2, parent: 1, group: 1, rss: 20}, {pid: 3}}
	bytes := map[int]uint64{1: 15, 2: 25}
	measure := func() Usage {
		return measureTrees(procs, []int{1}, func(pid int) (uint64, bool) {
			b, ok := bytes[pid]
			return b, ok
		})[1]
	}
	if u := measure(); u.Footprint == nil || *u.Footprint != 40 || u.Processes != 2 {
		t.Fatalf("full tree: %+v", u)
	}
	delete(bytes, 2)
	if u := measure(); u.Footprint != nil || u.RSS != 30 {
		t.Fatalf("partial tree: %+v", u)
	}
}
