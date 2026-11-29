package node

import "os"

// osVersion is the Linux distribution's name and version, such as
// "Ubuntu 24.04.1 LTS".
func osVersion() string {
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		if b, err := os.ReadFile(path); err == nil {
			return osReleaseName(string(b))
		}
	}
	return ""
}
