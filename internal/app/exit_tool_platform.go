package app

// An Exit's agent can add its own environment after the caller's. Local
// commands run on the borrowing Node even when the Exit runs in a container.
func exitToolPlatform(system, platform string) string {
	switch platform {
	case "darwin":
		platform = "macOS (Darwin, BSD command-line tools)"
	case "linux":
		platform = "Linux"
	case "windows":
		platform = "Windows"
	}
	separator := ""
	if system != "" {
		separator = "\n\n"
	}
	return system + separator + "Local shell commands run on the requesting machine, which uses " + platform +
		". Use its command syntax even if the model host reports a different environment."
}
