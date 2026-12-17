package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

func swapStatus() string {
	f, err := os.Open("/proc/swaps")
	if err != nil {
		return "unknown"
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	if !s.Scan() || !strings.HasPrefix(s.Text(), "Filename") {
		return "unknown"
	}
	state := "disabled"
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) < 2 || fields[1] != "partition" {
			return "unknown"
		}
		dev, err := filepath.EvalSymlinks(fields[0])
		if err != nil {
			return "unknown"
		}
		name := filepath.Base(dev)
		if !strings.HasPrefix(name, "dm-") {
			return "unencrypted"
		}
		id, err := os.ReadFile(filepath.Join("/sys/class/block", name, "dm/uuid"))
		if err != nil || !strings.HasPrefix(string(id), "CRYPT-") {
			return "unknown"
		}
		state = "encrypted"
	}
	if s.Err() != nil {
		return "unknown"
	}
	return state
}
