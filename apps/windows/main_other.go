//go:build !windows

// Command Vandra is the Windows app: a window on the Node it runs.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Vandra's app runs on Windows; elsewhere, run vandra node")
	os.Exit(1)
}
