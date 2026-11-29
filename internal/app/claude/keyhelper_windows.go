package claude

// printFile is a command printing the file at path, as Claude Code runs a
// key helper here: by cmd.exe, in which a quoted path is taken as it is.
func printFile(path string) string { return `type "` + path + `"` }
