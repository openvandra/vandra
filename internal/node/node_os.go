package node

import "runtime"

// osMeta encodes a device's OS into the Meta bytes a member or node record
// carries for the application, and metaOS reads it back. Meta holds only
// the OS for now; this is the one place that changes if it holds more.
func osMeta(os string) []byte {
	if os == "" {
		return nil
	}
	return []byte(os)
}

func metaOS(meta []byte) string { return string(meta) }

func nodeOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows", "linux":
		return runtime.GOOS
	default:
		return ""
	}
}
