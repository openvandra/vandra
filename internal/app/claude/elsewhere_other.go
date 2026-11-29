//go:build !darwin && !linux

package claude

// processInfo finds no process where the system's are not read: no session
// is shown running elsewhere.
func processInfo(int) (proc, bool) { return proc{}, false }
