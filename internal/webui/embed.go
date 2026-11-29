//go:build webui

package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

var dist, _ = fs.Sub(embedded, "dist")
