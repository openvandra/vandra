package plugin

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// validVersion reports whether v is a full semantic version, a pre-release
// allowed, without build metadata: two packages of one version must be
// one package, and build metadata would let them differ yet compare equal.
func validVersion(v string) bool {
	if v == "" || v[0] == 'v' {
		return false
	}
	sv := "v" + v
	return semver.IsValid(sv) && semver.Build(sv) == "" && semver.Canonical(sv) == sv
}

// Range is the Vandra versions a plugin runs on: every comparator must hold.
type Range struct{ comparators []comparator }

type comparator struct {
	op      string
	version string // with semver's "v"
}

var rangeOps = []string{">=", "<=", ">", "<", "="}

// parseRange reads comparators such as ">=0.3.0 <0.5.0", separated by
// spaces.
func parseRange(s string) (Range, error) {
	fields := strings.Fields(s)
	if len(fields) == 0 || len(fields) > 4 {
		return Range{}, fmt.Errorf("vandra: one to four comparators, got %q", s)
	}
	var r Range
	for _, f := range fields {
		op := ""
		for _, o := range rangeOps {
			if strings.HasPrefix(f, o) {
				op = o
				break
			}
		}
		v := strings.TrimPrefix(f, op)
		if op == "" || !validVersion(v) {
			return Range{}, fmt.Errorf("vandra: %q is not an operator and a version", f)
		}
		r.comparators = append(r.comparators, comparator{op, "v" + v})
	}
	return r, nil
}

// Allows reports whether version, as Vandra reports its own, is in r. A
// development build's ("devel" or its commit) runs every plugin: it is
// the newest code there is. Any other version that is not semantic is in
// no range.
func (r Range) Allows(version string) bool {
	if !validVersion(version) {
		return development(version)
	}
	v := "v" + version
	for _, c := range r.comparators {
		n := semver.Compare(v, c.version)
		ok := false
		switch c.op {
		case ">=":
			ok = n >= 0
		case "<=":
			ok = n <= 0
		case ">":
			ok = n > 0
		case "<":
			ok = n < 0
		case "=":
			ok = n == 0
		}
		if !ok {
			return false
		}
	}
	return true
}

// development reports whether version is what a development build
// reports: "devel", or the hex prefix of its commit.
func development(version string) bool {
	if version == "devel" {
		return true
	}
	if len(version) < 7 || len(version) > 40 {
		return false
	}
	for i := 0; i < len(version); i++ {
		if c := version[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
