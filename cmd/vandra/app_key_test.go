package main

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAppKeyPrintsControlLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the app is the Mac's")
	}
	dir, err := os.MkdirTemp("/tmp", "va")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	const answer = `{"pkcs8":"synthetic","public":"synthetic","network":"synthetic","node":"synthetic","url":"http://127.0.0.1:7878/"}`
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		line, err := bufio.NewReader(c).ReadString('\n')
		if err == nil && line != "app key\n" {
			err = fmt.Errorf("request %q", line)
		}
		if err == nil {
			_, err = fmt.Fprintln(c, answer)
		}
		done <- err
	}()
	var out bytes.Buffer
	if err := printAppKey(&out, []string{"--dir", dir}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out.String() != answer+"\n" {
		t.Fatalf("output %q", out.String())
	}
}

func TestAppKeyRejectsArguments(t *testing.T) {
	if err := printAppKey(&bytes.Buffer{}, []string{"extra"}); err == nil {
		t.Fatal("unexpected argument accepted")
	}
}
