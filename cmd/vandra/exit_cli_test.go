package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestExitCLIUnverifiedAfterUpdateInPlace(t *testing.T) {
	program := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(program, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	release := make(chan struct{})
	c := newExitCLI(program, "2.1.318", func(context.Context, string) string {
		reads.Add(1)
		<-release
		return "2.1.400"
	})
	if c.current() != "2.1.318" || reads.Load() != 0 {
		t.Fatal("unchanged CLI read again")
	}
	if err := os.WriteFile(program, []byte("updated"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Asked again while the read is under way, it still attests nothing.
	if first, again := c.current(), c.current(); first != "" || again != "" {
		t.Fatal("updated CLI still attested with the old version")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for c.current() != "2.1.400" {
		if time.Now().After(deadline) {
			t.Fatal("updated CLI never read")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reads.Load() != 1 {
		t.Fatalf("read %d times", reads.Load())
	}
}

func TestExitCLIMissingIsReadSparingly(t *testing.T) {
	program := filepath.Join(t.TempDir(), "claude")
	var reads atomic.Int32
	c := newExitCLI(program, "", func(context.Context, string) string {
		reads.Add(1)
		return ""
	})
	deadline := time.Now().Add(5 * time.Second)
	for reads.Load() == 0 {
		if c.current() != "" || time.Now().After(deadline) {
			t.Fatal("missing CLI attested or never read")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	for range 100 {
		c.current()
	}
	if reads.Load() != 1 {
		t.Fatalf("read a missing CLI %d times in a moment", reads.Load())
	}
}
