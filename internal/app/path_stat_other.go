//go:build !unix && !windows

package app

import (
	"errors"
	"os"
)

// Files are not told apart here: checkLinks refuses them all.

var absentErrors []error

func pathStat(path string) (os.FileInfo, error) { return os.Stat(path) }

func linkCount(*os.File, os.FileInfo) (uint64, bool) { return 0, false }

func linkNames(*os.File) ([]string, error) { return nil, errors.ErrUnsupported }

func openedName(f *os.File) (string, error) { return f.Name(), nil }

func (g *pathFilter) blockedAlias(string, os.FileInfo) bool { return false }
