package node

import (
	"context"
	"testing"
	"time"
)

func TestEndpointFileNotifiesRunningNode(t *testing.T) {
	dir := shortDir(t)
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changed := make(chan struct{}, 1)
	stopped := make(chan struct{})
	go func() {
		serveControl(ctx, ln, nil, nil, nil, nil, nil, nil, func() { changed <- struct{}{} }, nil, nil)
		close(stopped)
	}()
	defer func() { _ = ln.Close(); <-stopped }()
	if err := AddEndpoint(dir, "https://user.test/"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("file change did not notify Node")
	}
	if err := RemoveEndpoint(dir, "https://user.test/"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("removal did not notify Node")
	}
}
