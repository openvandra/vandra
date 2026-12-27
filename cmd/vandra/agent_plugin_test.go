package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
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

func TestPluginLauncherWritesToLockedDirAfterParentSymlinkFlip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX symlink and shell script plugin")
	}
	root := t.TempDir()
	dirA := filepath.Join(root, "a", "state")
	dirB := filepath.Join(root, "b", "state")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "current")
	if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
		t.Fatal(err)
	}

	// Build launcher with the unpinned alias path before flipping the symlink,
	// mirroring runNode constructing AgentManagement before node.Run locks Dir.
	launch := launcher("/bin/false", filepath.Join(link, "state"), app.NativeSignIn{})

	// Flip parent symlink from a -> b while running.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "b"), link); err != nil {
		t.Fatal(err)
	}

	// Fake plugin reads the init JSON line, extracts "dir", and writes a file there.
	script := filepath.Join(root, "fake-plugin.sh")
	body := `#!/bin/sh
IFS= read -r line
dir=$(printf '%s\n' "$line" | sed -n 's/.*"dir":"\([^"]*\)".*/\1/p')
if [ -n "$dir" ]; then
    printf 'hello-from-plugin\n' > "$dir/written.txt"
fi
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, _ = launch(ctx, app.AgentLaunch{
		ID:   "custom",
		Argv: []string{script},
		Dir:  dirA,
	})

	wroteA := filepath.Join(dirA, "agents", "custom", "written.txt")
	if data, err := os.ReadFile(wroteA); err != nil || string(data) != "hello-from-plugin\n" {
		t.Fatalf("plugin did not write to locked dir A (%s): %q, %v", wroteA, string(data), err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "agents")); !os.IsNotExist(err) {
		t.Fatalf("plugin leaked files into dir B: %v", err)
	}
}
