package main

import (
	"slices"
	"testing"
)

func TestParsePlugin(t *testing.T) {
	ext, err := parsePlugin("myagent=/opt/myagent --serve")
	if err != nil {
		t.Fatalf("parsePlugin: %v", err)
	}
	if ext.id != "myagent" || !slices.Equal(ext.argv, []string{"/opt/myagent", "--serve"}) {
		t.Fatalf("parsed %+v", ext)
	}
	for _, bad := range []string{"noequals", "=command", "id=", "id=   ", "claude=/x"} {
		if _, err := parsePlugin(bad); err == nil {
			t.Fatalf("parsePlugin(%q) was accepted", bad)
		}
	}
}
