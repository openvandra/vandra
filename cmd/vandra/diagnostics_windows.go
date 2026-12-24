package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func diagnosticSink() *os.File {
	sink := os.Stderr
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil || windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(null.Fd())) != nil {
		os.Exit(1)
	}
	os.Stderr = null
	return sink
}
