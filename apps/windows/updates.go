//go:build windows

package main

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/apps/windows/relaunch"
	"golang.org/x/sys/windows"
)

// updates notices a new version installed in place of this app, as the
// Node's updater or the installer does, and calls onUpdate once, when its
// file has stopped changing.
type updates struct{ stop chan struct{} }

// fileInfo is what is at path now, the file's identity read with it: one
// from os.Stat is read only when first compared, by which time an update
// may have put another file there. It lets the file be moved meanwhile.
func fileInfo(path string) (os.FileInfo, error) {
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(utf16(path), windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer func() { _ = f.Close() }()
	return f.Stat()
}

func watchUpdates(exe string, onUpdate func()) *updates {
	u := &updates{stop: make(chan struct{})}
	first, err := fileInfo(exe)
	if err != nil {
		return u
	}
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		var last os.FileInfo
		for {
			select {
			case <-u.stop:
				return
			case <-tick.C:
			}
			now, err := fileInfo(exe)
			if err != nil || os.SameFile(first, now) {
				last = nil
				continue
			}
			if last != nil && os.SameFile(last, now) && last.Size() == now.Size() && last.ModTime().Equal(now.ModTime()) {
				onUpdate()
				return
			}
			last = now
		}
	}()
	return u
}

// startDetached starts the program at exe on its own.
func startDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Env = relaunch.Environment(os.Getenv)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// pageLog is the app's log, beside the Node's: what went wrong in the
// page, which has none of its own here, and in the app.
func pageLog(logs string) *slog.Logger {
	path := filepath.Join(logs, "app.log")
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(slog.NewTextHandler(f, nil))
}
