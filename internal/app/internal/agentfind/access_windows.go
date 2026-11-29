package agentfind

import "os"

// executable is never asked on Windows, which runs files by extension.
func executable(string) bool { return true }

// writable tries a file in dir: Windows' access lists say more than its
// attributes do.
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".vandra-write-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
