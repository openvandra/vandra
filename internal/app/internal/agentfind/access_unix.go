//go:build !windows

package agentfind

import "golang.org/x/sys/unix"

func executable(path string) bool { return unix.Access(path, unix.X_OK) == nil }

func writable(dir string) bool { return unix.Access(dir, unix.W_OK) == nil }
