package main

import "strings"

const module = "github.com/openvandra/vandra"

// rank orders the layers; a layer may only depend on lower ranks. The
// transport and protocol layers are keywire's, outside the module.
var rank = map[string]int{"app": 1}

// unit is the architectural unit a Go import path belongs to: a layer name,
// "node", "webui", "cloudflare", "proto", "cmd", "scripts", "test", or ""
// for code outside the module.
func unit(path string) string {
	rest, ok := strings.CutPrefix(path, module+"/")
	if !ok {
		return ""
	}
	parts := strings.Split(rest, "/")
	if parts[0] == "internal" && len(parts) > 1 {
		return parts[1]
	}
	return parts[0]
}

func facade(layer string) string { return module + "/internal/" + layer }

// goImportAllowed reports whether package from may import package to.
func goImportAllowed(from, to string) bool {
	f, t := unit(from), unit(to)
	if f == "admission" || f == "router" || f == "provider" {
		return t == "" || f == t
	}
	if t == "" || f == t {
		return true
	}
	if f == "exit" || f == "bridge" {
		return (t == "apppb" && to == facade(t)) || (f == "exit" && t == "bridge" && to == facade(t))
	}
	if f == "app" && (t == "exit" || t == "bridge" || t == "router" || t == "provider" || t == "apppb") {
		return to == facade(t)
	}
	// proto embeds the source of the proto files, for the package that
	// reads the API's comments from it.
	if t == "proto" && f == "app" {
		return from == module+"/internal/app/internal/api" && to == module+"/proto"
	}
	// mcp is a leaf, of the standard library alone: what serves tools
	// over MCP, for the app's /mcp and apiclient's vandra mcp.
	if f == "mcp" {
		return false
	}
	if t == "mcp" && (f == "app" || f == "apiclient") {
		return to == facade(t)
	}
	switch f {
	case "cmd", "scripts", "test":
		return true
	case "node":
		return t != "cmd"
	}
	rf, tf := rank[f], rank[t]
	if rf == 0 || tf == 0 {
		return false
	}
	return tf < rf && to == facade(t)
}

// protoImportAllowed reports whether a proto file in layer from may import a
// proto file in layer to.
func protoImportAllowed(from, to string) bool {
	rf, tf := rank[from], rank[to]
	return rf > 0 && tf > 0 && tf <= rf
}

// tsDepAllowed reports whether workspace package from may depend on to.
// Apps sit above every package.
func tsDepAllowed(from, to string) bool {
	if strings.HasPrefix(from, "apps/") {
		return !strings.HasPrefix(to, "apps/")
	}
	rf, tf := rank[strings.TrimPrefix(from, "packages/")], rank[strings.TrimPrefix(to, "packages/")]
	return rf > 0 && tf > 0 && tf < rf
}
