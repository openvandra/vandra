package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
)

// CheckAgentMemoryScope reports the parent of the checked cgroup.
// The holder must be a sibling of the Node to preserve inherited limits.
func CheckAgentMemoryScope(high, limit uint64) (string, error) {
	memberships, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	defer func() { _ = memberships.Close() }()
	return checkMemoryLeaf(memberships, os.DirFS("/sys/fs/cgroup"), high, limit)
}

func checkMemoryLeaf(memberships io.Reader, root fs.FS, high, limit uint64) (string, error) {
	dir, ok := unifiedGroup(memberships)
	if !ok || dir == "." {
		return "", errors.New("agent memory limits require a visible cgroup v2 hierarchy")
	}
	for _, attr := range []struct {
		name  string
		bytes uint64
	}{{"memory.high", high}, {"memory.max", limit}} {
		value := groupValue(root, path.Join(dir, attr.name), "")
		if value == "" {
			return "", errors.New("agent memory limits require the cgroup v2 memory controller")
		}
		want := strconv.FormatUint(attr.bytes, 10)
		if attr.bytes == 0 {
			want = "max"
		}
		if value != want {
			return "", fmt.Errorf("agent memory scope requires %s=%s", attr.name, want)
		}
	}
	return path.Dir(dir), nil
}
