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
