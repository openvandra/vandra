package codex

import "golang.org/x/sys/windows"

// elevated reports whether the Node runs with administrator rights, as
// every program of Windows' built-in Administrator does.
func elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
