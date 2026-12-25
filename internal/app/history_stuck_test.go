//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// A directory whose reading the file system holds up, as macOS holds one
// under Desktop until its prompt is answered, holds up neither the Node's
// other writes nor the rest of its history.
func TestAStuckDirectoryHoldsUpNoWrites(t *testing.T) {
	f := newFixture(t)
	f.stop()
	stuck := t.TempDir()
	fifo := filepath.Join(stuck, ".git")
	if err := exec.Command("mkfifo", fifo).Run(); err != nil {
		t.Fatal(err)
	}
	// Opening the FIFO for writing lets its blocked reader go.
	t.Cleanup(func() {
		if w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
	})
	fine := realDir(t.TempDir())
	f.agent.setHistory([]Past{{Native: "stuck", Cwd: stuck}, {Native: "fine", Cwd: fine}}, nil)

	read := make(chan struct{})
	go func() {
		defer close(read)
		f.app.readHistory(f.ctx)
	}()
	time.Sleep(100 * time.Millisecond)
	wrote := make(chan error, 1)
	go func() {
		wrote <- f.app.srv.Update(f.ctx, func(state.Tx) error { return nil })
	}()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("a write waited on a stuck directory")
	}
	select {
	case <-read:
	case <-time.After(lookTimeout + 5*time.Second):
		t.Fatal("history waited on a stuck directory")
	}
	if p := f.waitPast("gate:fine", func(p *apppb.PastSession) bool { return p != nil }); p.GetGone() {
		t.Fatalf("fine: %v", p)
	}
	if p := f.waitPast("gate:stuck", func(p *apppb.PastSession) bool { return p != nil }); p.GetGone() {
		t.Fatalf("stuck: %v", p)
	}
}
