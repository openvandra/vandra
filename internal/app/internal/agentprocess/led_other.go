//go:build !linux && !windows

package agentprocess

import "context"

// ledBy are the processes parent runs that each lead a group.
func ledBy(ctx context.Context, parent int) ([]int, error) {
	procs, err := list(ctx)
	if err != nil {
		return nil, err
	}
	var led []int
	for _, p := range procs {
		if p.parent == parent && p.group == p.pid {
			led = append(led, p.pid)
		}
	}
	return led, nil
}
