package plugin

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"
)

// shippedFS holds the manifests of the plugins in the vandra binary, one
// file per plugin named by its id. They are trusted through the release
// signature, so they carry no publisher or files.
//
//go:embed shipped/*.json
var shippedFS embed.FS

// shippedIDs are the shipped plugins' ids, which no other plugin may take.
var shippedIDs = func() map[string]bool {
	entries, err := fs.ReadDir(shippedFS, "shipped")
	if err != nil {
		panic(err)
	}
	ids := make(map[string]bool, len(entries))
	for _, e := range entries {
		ids[strings.TrimSuffix(e.Name(), ".json")] = true
	}
	return ids
}()

var shipped = sync.OnceValues(func() (map[string]*Manifest, error) {
	out := make(map[string]*Manifest, len(shippedIDs))
	for id := range shippedIDs {
		b, err := shippedFS.ReadFile("shipped/" + id + ".json")
		if err != nil {
			return nil, err
		}
		m, err := ParseManifest(b, true)
		if err != nil {
			return nil, err
		}
		if m.ID != id {
			return nil, fmt.Errorf("shipped/%s.json names %q", id, m.ID)
		}
		out[id] = m
	}
	return out, nil
})

// Shipped answers the manifests of the plugins Vandra ships, by id.
func Shipped() (map[string]*Manifest, error) { return shipped() }
