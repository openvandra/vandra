package netroute

import (
	"context"

	"golang.org/x/sys/windows/registry"
)

// System is the proxy Windows' Internet settings set for the user.
func System(context.Context) (Route, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return Route{}, false
	}
	defer func() { _ = k.Close() }()
	enabled, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ := k.GetStringValue("ProxyServer")
	override, _, _ := k.GetStringValue("ProxyOverride")
	return fromWindows(enabled == 1, server, override)
}
