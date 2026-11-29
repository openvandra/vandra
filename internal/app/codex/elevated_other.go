//go:build !windows

package codex

func elevated() bool { return false }
