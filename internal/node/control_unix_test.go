//go:build darwin || linux

package node

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestControlDirectoryAndPeer(t *testing.T) {
	dir := shortDir(t)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if checkControlDir(dir) == nil {
		t.Fatal("client accepted a shared directory")
	}
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if err := checkControlDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, controlName)
	for file, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
		st, err := os.Stat(file)
		if err != nil || st.Mode().Perm() != mode {
			t.Fatalf("expected mode %o on %s: %v %v", mode, file, st, err)
		}
	}
	if other, err := bindControl(path); err == nil {
		_ = other.Close()
		t.Fatal("replaced a live socket")
	}
	client, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if err := ln.(*controlListener).SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	for _, c := range []net.Conn{client, server} {
		if err := checkControlUID(c, os.Geteuid()); err != nil {
			t.Fatal(err)
		}
		if checkControlUID(c, os.Geteuid()+1) == nil {
			t.Fatal("accepted a different UID")
		}
	}
}

func TestControlDirectoryRejectsSymlinksAndForeignOwner(t *testing.T) {
	dir := shortDir(t)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, link + "/"} {
		if secureControlDir(path) == nil {
			t.Errorf("server followed directory symlink %q", path)
		}
		if checkControlDir(path) == nil {
			t.Errorf("client followed directory symlink %q", path)
		}
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, 1, -1); err != nil {
			t.Fatal(err)
		}
		if secureControlDir(dir) == nil || checkControlDir(dir) == nil {
			t.Fatal("accepted a foreign directory")
		}
	}
}
