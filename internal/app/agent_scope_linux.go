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

// CheckAgentMemoryScope checks the leaf itself. A zero requests an
// unrestricted leaf before moving a holder to a sibling systemd scope.
func CheckAgentMemoryScope(high, limit uint64) error {
	memberships, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return err
	}
	defer memberships.Close()
	return checkMemoryLeaf(memberships, os.DirFS("/sys/fs/cgroup"), high, limit)
}

func checkMemoryLeaf(memberships io.Reader, root fs.FS, high, limit uint64) error {
	dir, ok := unifiedGroup(memberships)
	if !ok {
		return errors.New("agent memory limits require a visible cgroup v2 hierarchy")
	}
	for _, attr := range []struct {
		name  string
		bytes uint64
	}{{"memory.high", high}, {"memory.max", limit}} {
		value := groupValue(root, path.Join(dir, attr.name), "")
		if value == "" {
			return errors.New("agent memory limits require the cgroup v2 memory controller")
		}
		want := strconv.FormatUint(attr.bytes, 10)
		if attr.bytes == 0 {
			want = "max"
		}
		if value != want {
			return fmt.Errorf("agent memory scope requires %s=%s", attr.name, want)
		}
	}
	return nil
}
