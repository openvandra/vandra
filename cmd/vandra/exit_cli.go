package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// exitCLI is an agent CLI as the Exit last checked it. Its version holds
// only while the file it resolves to is the one checked: an update in
// place leaves it unverified until it is read again.
type exitCLI struct {
	program string
	mu      sync.Mutex
	seen    cliFile
	version string
	reading bool
	// missing and wait pace reads of a CLI that cannot be found: each
	// failure doubles the wait, up to a minute.
	missing time.Time
	wait    time.Duration
	// read gives the version of the CLI at a path; a variable for tests.
	read func(ctx context.Context, program string) string
}

type cliFile struct {
	path string
	info os.FileInfo
}

// same reports whether a and b are the same file, unchanged: its path,
// identity (inode on POSIX), size and modification time.
func (a cliFile) same(b cliFile) bool {
	return a.info != nil && b.info != nil && a.path == b.path && os.SameFile(a.info, b.info) &&
		a.info.Size() == b.info.Size() && a.info.ModTime().Equal(b.info.ModTime())
}

func identify(program string) (cliFile, bool) {
	path, err := filepath.EvalSymlinks(program)
	if err != nil {
		return cliFile{}, false
	}
	st, err := os.Stat(path)
	if err != nil {
		return cliFile{}, false
	}
	return cliFile{path: path, info: st}, true
}

func newExitCLI(program, version string, read func(context.Context, string) string) *exitCLI {
	c := &exitCLI{program: program, version: version, read: read}
	c.seen, _ = identify(program)
	return c
}

// current is the version to attest, "" while the CLI's file has changed
// since it was read; a change starts reading it again.
func (c *exitCLI) current() string {
	now, ok := identify(c.program)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok && now.same(c.seen) && !c.reading {
		return c.version
	}
	if !ok && time.Since(c.missing) < c.wait {
		return ""
	}
	if !c.reading {
		c.reading = true
		go c.refresh()
	}
	return ""
}

func (c *exitCLI) refresh() {
	before, _ := identify(c.program)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	version := c.read(ctx, c.program)
	cancel()
	after, ok := identify(c.program)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reading = false
	if !ok {
		c.missing, c.wait = time.Now(), min(max(2*c.wait, time.Second), time.Minute)
		return
	}
	c.wait = 0
	if before.same(after) {
		c.seen, c.version = after, version
	}
}
