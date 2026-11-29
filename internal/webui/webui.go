// Package webui holds the web client a Node serves. Builds tagged webui
// embed the client built into dist; others serve a page saying it is
// missing.
package webui

import (
	"io/fs"
	"mime"
	"testing/fstest"
)

func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

var missing = fstest.MapFS{
	"index.html": {Data: []byte(`<!doctype html><title>Vandra</title><p>The web client is not built into this binary. Run <code>make web</code>, then start the Node with <code>-web internal/webui/dist</code> or build with <code>-tags webui</code>.</p>`)},
}

// FS returns the web client.
func FS() fs.FS {
	if dist != nil {
		return dist
	}
	return missing
}
