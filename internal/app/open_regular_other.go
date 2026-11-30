//go:build !unix

package app

import "os"

// openNoWait opens path. Windows has no pipes among a folder's files (its
// named pipes answer an open at once, or fail), so a plain open does not
// wait.
func openNoWait(path string) (*os.File, error) { return os.Open(path) }
