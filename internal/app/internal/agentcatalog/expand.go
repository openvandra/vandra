package agentcatalog

import (
	"fmt"
	"slices"
	"strings"
)

// Vars are what an operation's argv names.
type Vars struct {
	// Package and Version are what it installs; Version is a release
	// number or a channel such as "latest".
	Package, Version string
	// Prefix is where it installs: the installation's for an update, the
	// user prefix for an install asked with one, else empty.
	Prefix string
	// Script is the path of the vendor's installer DownloadScript wrote.
	Script string
	// Program is the path of the installation an update replaces, for a
	// program that updates itself on request: that one is run, not
	// whichever the search path finds first.
	Program string
}

// InstallArgv is the argv that installs m's agent: Install, followed by
// VersionArgs when v.Version is a concrete release number and PrefixArgs
// when v names a prefix.
func (m Method) InstallArgv(v Vars) ([]string, error) {
	argv := m.Install
	if len(m.VersionArgs) > 0 {
		if _, ok := ParseVersionString(v.Version); ok {
			argv = with(argv, m.VersionArgs...)
		}
	}
	if v.Prefix != "" {
		if len(m.PrefixArgs) == 0 {
			return nil, fmt.Errorf("agentcatalog: %v installs under no other prefix", m.Method)
		}
		argv = with(argv, m.PrefixArgs...)
	}
	return Expand(argv, v)
}

// TakesVersion says m's installer is given the release to install, which
// it otherwise chooses itself.
func (m Method) TakesVersion() bool {
	return Names(m.Install, "{version}") || Names(m.Update, "{version}") || Names(m.VersionArgs, "{version}")
}

// UpdateArgv is the argv that updates an installation of m's agent in
// place; nil when the program updates itself with no command to ask it.
func (m Method) UpdateArgv(v Vars) ([]string, error) {
	if len(m.Update) == 0 {
		return nil, nil
	}
	argv := m.Update
	if len(m.VersionArgs) > 0 {
		if _, ok := ParseVersionString(v.Version); ok {
			argv = with(argv, m.VersionArgs...)
		}
	}
	return Expand(argv, v)
}

// Names says whether argv names variable, such as "{script}".
func Names(argv []string, variable string) bool {
	return slices.ContainsFunc(argv, func(arg string) bool { return strings.Contains(arg, variable) })
}

// Expand fills argv's variables from v, in one pass, so a value is never
// read for variables. Every variable argv names must be set.
func Expand(argv []string, v Vars) ([]string, error) {
	vals := [][2]string{{"{package}", v.Package}, {"{version}", v.Version}, {"{prefix}", v.Prefix}, {"{script}", v.Script}, {"{program}", v.Program}}
	var pairs []string
	for _, x := range vals {
		pairs = append(pairs, x[0], x[1])
	}
	fill := strings.NewReplacer(pairs...)
	out := make([]string, 0, len(argv))
	for _, arg := range argv {
		for _, x := range vals {
			if x[1] == "" && strings.Contains(arg, x[0]) {
				return nil, fmt.Errorf("agentcatalog: %s is not set", x[0])
			}
		}
		out = append(out, fill.Replace(arg))
	}
	return out, nil
}
