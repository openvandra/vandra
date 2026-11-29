package agentprocess

import (
	"regexp"
	"strings"
)

// npmEntry matches cmd-shim's node invocation, in the forms its versions
// write, not arbitrary batch syntax.
var npmEntry = regexp.MustCompile(`(?m)^\s*(?:endLocal & goto #_undefined_# 2>NUL (?:&|\|\| title %COMSPEC% &) )?"%_prog%"\s+"%dp0%[\\/]([^"\r\n]+)"\s+%\*\s*$`)

// npmProgram matches a shim that runs a package's own executable, as
// packages that ship a native build have it.
var npmProgram = regexp.MustCompile(`(?m)^\s*"%dp0%[\\/]([^"\r\n]+)"\s+%\*\s*$`)

// npmTarget is what an npm shim runs, relative to its folder: a script for
// node, or with native, a program run as it is.
func npmTarget(shim string) (path string, native, ok bool) {
	shim = strings.ReplaceAll(shim, "\r\n", "\n")
	scripts, programs := npmEntry.FindAllStringSubmatch(shim, 2), npmProgram.FindAllStringSubmatch(shim, 2)
	switch {
	case len(scripts) == 1 && len(programs) == 0:
		path = scripts[0][1]
	case len(programs) == 1 && len(scripts) == 0:
		path, native = programs[0][1], true
	default:
		return "", false, false
	}
	path = strings.ReplaceAll(path, `\`, "/")
	ext := ".js"
	if native {
		ext = ".exe"
	}
	if !strings.HasPrefix(path, "node_modules/") || !strings.HasSuffix(strings.ToLower(path), ext) {
		return "", false, false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, ":%\x00") {
			return "", false, false
		}
	}
	return path, native, true
}

// NPMTarget is what an npm shim runs, relative to its folder, as npmTarget
// says, for those that look for an agent's program without running it.
func NPMTarget(shim string) (path string, native, ok bool) { return npmTarget(shim) }
