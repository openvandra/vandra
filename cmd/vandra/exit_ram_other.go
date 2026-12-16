//go:build !linux && !darwin

package main

import "errors"

func openRAMDisk(string) (*ramDisk, error) {
	return nil, errors.New("holding sessions in memory is not supported here")
}
