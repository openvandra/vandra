// Command installrelease atomically installs a signed release directory.
package main

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: installrelease STAGED DESTINATION")
		os.Exit(2)
	}
	staged, destination := os.Args[1], os.Args[2]
	err := unix.RenamexNp(staged, destination, unix.RENAME_EXCL)
	if errors.Is(err, unix.EEXIST) {
		// Leave the previous build in staging for the caller's cleanup.
		err = unix.RenamexNp(staged, destination, unix.RENAME_SWAP)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "installrelease:", err)
		os.Exit(1)
	}
}
