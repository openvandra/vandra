//go:build !linux && !darwin

package main

import (
	"errors"
	"os"
)

func openRAMDisk(string) (*ramDisk, error) {
	return nil, errors.New("holding sessions in memory is not supported here")
}

func exitStorage(string, string) (*ramDisk, *os.File) { return nil, nil }

func swapStatus() string { return "unknown" }

func checkVault(*os.File, []byte) bool { return false }
func checkMount(string) bool           { return false }
