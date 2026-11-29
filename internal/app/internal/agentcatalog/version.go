package agentcatalog

import (
	"regexp"
	"strconv"
	"strings"
)

// Version is a release number: dot-separated numbers and an optional
// pre-release, as semantic versioning orders them.
type Version struct {
	nums []uint64
	pre  []string
}

// versionToken finds a version within a program's output, such as
// "2.1.211" in "2.1.211 (Claude Code)" or "codex-cli 0.172.0".
var versionToken = regexp.MustCompile(`(?:^|[^0-9A-Za-z.])v?([0-9]+(?:\.[0-9]+){1,3}(?:-[0-9A-Za-z.-]+)?)(?:\+[0-9A-Za-z.-]+)?(?:$|[^0-9A-Za-z.+-])`)

// ParseVersion reads the version a program printed for its recipe's
// Version argv: the first version number in it, past a name or a "v".
func (r Recipe) ParseVersion(output string) string {
	if len(output) > 4<<10 {
		output = output[:4<<10]
	}
	for _, line := range strings.Split(output, "\n") {
		m := versionToken.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		if _, ok := ParseVersionString(m[1]); ok {
			return m[1]
		}
	}
	return ""
}

// ParseVersionString reads a version as published, such as "0.172.0" or
// "0.174.0-alpha.9"; a Homebrew cask's ",build" suffix is not part of it.
func ParseVersionString(s string) (Version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, ",+"); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 4 {
		return Version{}, false
	}
	var v Version
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil || p == "" || (len(p) > 1 && p[0] == '0') {
			return Version{}, false
		}
		v.nums = append(v.nums, n)
	}
	if hasPre {
		if pre == "" {
			return Version{}, false
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" || strings.Trim(id, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-") != "" {
				return Version{}, false
			}
			v.pre = append(v.pre, id)
		}
	}
	return v, true
}

// Compare orders a and b: -1, 0 or 1.
func (a Version) Compare(b Version) int {
	for i := 0; i < max(len(a.nums), len(b.nums)); i++ {
		x, y := at(a.nums, i), at(b.nums, i)
		if x != y {
			return cmp(x < y)
		}
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < min(len(a.pre), len(b.pre)); i++ {
		if c := comparePre(a.pre[i], b.pre[i]); c != 0 {
			return c
		}
	}
	if len(a.pre) == len(b.pre) {
		return 0
	}
	return cmp(len(a.pre) < len(b.pre))
}

// Newer says whether latest is newer than installed, or nil when either
// cannot be read, so the two cannot be compared.
func Newer(installed, latest string) *bool {
	a, ok := ParseVersionString(installed)
	if !ok {
		return nil
	}
	b, ok := ParseVersionString(latest)
	if !ok {
		return nil
	}
	newer := b.Compare(a) > 0
	return &newer
}

func comparePre(a, b string) int {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	switch {
	case errA == nil && errB == nil:
		if x == y {
			return 0
		}
		return cmp(x < y)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func at(nums []uint64, i int) uint64 {
	if i < len(nums) {
		return nums[i]
	}
	return 0
}

func cmp(less bool) int {
	if less {
		return -1
	}
	return 1
}
