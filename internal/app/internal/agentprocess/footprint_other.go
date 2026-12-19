//go:build !darwin

package agentprocess

func footprint(int) (uint64, bool) { return 0, false }
