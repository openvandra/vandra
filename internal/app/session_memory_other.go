//go:build !darwin && !linux

package app

// Use CPU capacity alone where a physical memory probe is unavailable.
func sessionMemory() uint64 { return 0 }
