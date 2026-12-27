//go:build unix && !darwin && !linux

package app

import "os"

// These systems do not tell the path of an open file; descriptors are
// refused by name.
func openedName(f *os.File) (string, error) { return f.Name(), nil }
