//go:build !windows

package claude

import "strings"

// printFile is a shell command printing the file at path, as Claude Code
// runs a key helper here: by sh.
func printFile(path string) string {
	return "cat '" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
