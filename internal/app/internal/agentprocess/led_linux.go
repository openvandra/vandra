package agentprocess

import (
	"context"
	"errors"
	"os"
	"strconv"
)

// ledBy are the processes parent runs that each lead a group. They are read
// from the system itself, as a container may have no ps.
func ledBy(ctx context.Context, parent int) ([]int, error) {
	dir, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var led []int
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		stat, err := statOf(pid)
		// Another user's may be hidden, and is none of these.
		if errors.Is(err, errGone) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if string(stat[1]) == strconv.Itoa(parent) && string(stat[2]) == name {
			led = append(led, pid)
		}
	}
	return led, nil
}
