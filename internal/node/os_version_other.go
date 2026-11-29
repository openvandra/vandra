//go:build !linux && !darwin && !windows

package node

func osVersion() string { return "" }
