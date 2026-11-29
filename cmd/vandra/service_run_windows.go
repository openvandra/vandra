package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// parentGone closes once the process that started this one exits.
func parentGone() (<-chan struct{}, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(os.Getppid()))
	if err != nil {
		return nil, err
	}
	gone := make(chan struct{})
	go func() {
		_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
		_ = windows.CloseHandle(h)
		close(gone)
	}()
	return gone, nil
}
