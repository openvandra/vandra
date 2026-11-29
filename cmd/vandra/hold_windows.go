package main

import "os"

// readyOut is the holder's standard output, which says once it is ready.
type readyOut struct{ *os.File }
