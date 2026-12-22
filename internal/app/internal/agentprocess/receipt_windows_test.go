package agentprocess

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAReceiptInPlaceOfALinkOrDirectoryIsRefused(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "0123456789abcdef")
	if r, err := ReadReceipt(socket); r != "" || err != nil {
		t.Fatalf("none kept: read %q, %v", r, err)
	}
	if err := os.Mkdir(receiptPath(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReceipt(socket); err == nil {
		t.Fatal("read a directory")
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(dir, "fedcba9876543210")
	if err := os.Symlink(target, receiptPath(linked)); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if _, err := ReadReceipt(linked); err == nil {
		t.Fatal("read through a link")
	}
}
