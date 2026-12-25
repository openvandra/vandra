// Package protosource holds the source of Vandra's own proto files, from
// which the Node reads the comments its compiled descriptors drop.
package protosource

import "embed"

// Files are the proto files, under the paths they import each other by.
//
//go:embed vandra/app/v1/*.proto
var Files embed.FS
