//go:build !darwin

package node

import "os"

// machineName is the host name.
func machineName() string {
	host, _ := os.Hostname()
	return host
}
