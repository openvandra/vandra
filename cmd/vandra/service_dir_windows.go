//go:build windows

package main

import "os"

func checkServiceDirOwner(os.FileInfo) error { return nil }
