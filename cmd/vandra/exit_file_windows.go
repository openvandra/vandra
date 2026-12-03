package main

import (
	"errors"
	"os"
)

func openExitProviderFile(string, bool) (*os.File, error) {
	return nil, errors.New("standalone Exit hosting is not supported on Windows")
}
