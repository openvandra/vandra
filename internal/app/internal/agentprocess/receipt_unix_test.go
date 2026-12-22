//go:build !windows

package agentprocess

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A receipt is read only from a regular file of its own: a link or a pipe
// in its place is refused, and promptly.
func TestAReceiptInPlaceOfALinkOrPipeIsRefused(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(elsewhere, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(dir, "0123456789abcdef")
	if err := os.Symlink(elsewhere, receiptPath(linked)); err != nil {
		t.Fatal(err)
	}
	piped := filepath.Join(dir, "fedcba9876543210")
	if err := syscall.Mkfifo(receiptPath(piped), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, socket := range []string{linked, piped} {
		done := make(chan error, 1)
		go func() {
			_, err := ReadReceipt(socket)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: read", filepath.Base(socket))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: reading blocked", filepath.Base(socket))
		}
		if same, err := Holds(socket, "0123456789abcdef0123456789abcdef"); same || err == nil {
			t.Errorf("%s: held %v, %v", filepath.Base(socket), same, err)
		}
	}
}
