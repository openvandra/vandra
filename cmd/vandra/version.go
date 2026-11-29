package main

import (
	"runtime/debug"
	"strconv"
)

// version is set at link time (-X main.version=...) by image builds.
var version string

// built is set at link time (-X main.built=...) to the build's commit time
// in unix seconds, as make vandra does, so that Nodes can tell the newer
// build.
var built string

// buildVersion returns version, else the commit the Go toolchain recorded, else "devel".
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 12 {
				return s.Value[:12]
			}
		}
	}
	return "devel"
}

// buildStamp is built as a number; 0, the oldest, for a build without one.
func buildStamp() int64 {
	n, err := strconv.ParseInt(built, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
