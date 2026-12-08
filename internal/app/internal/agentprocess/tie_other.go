//go:build !linux && !windows

package agentprocess

import "syscall"

func tie(*syscall.SysProcAttr) {}
