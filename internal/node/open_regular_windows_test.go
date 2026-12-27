//go:build windows

package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestOpenRegularUploadWindowsHandleChecks(t *testing.T) {
	if err := checkWindowsRegularHandle(windows.FILE_TYPE_DISK, windows.FILE_ATTRIBUTE_NORMAL); err != nil {
		t.Fatalf("regular disk file rejected: %v", err)
	}
	if err := checkWindowsRegularHandle(windows.FILE_TYPE_DISK, windows.FILE_ATTRIBUTE_REPARSE_POINT); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("reparse point err = %v", err)
	}
	if err := checkWindowsRegularHandle(windows.FILE_TYPE_PIPE, windows.FILE_ATTRIBUTE_NORMAL); err == nil {
		t.Fatal("accepted pipe handle")
	}
	if err := checkWindowsRegularHandle(windows.FILE_TYPE_DISK, windows.FILE_ATTRIBUTE_DIRECTORY); err == nil {
		t.Fatal("accepted directory handle")
	}

	dir := t.TempDir()
	reg := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(reg, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, info, err := openRegularUpload(reg)
	if err != nil {
		t.Fatalf("openRegularUpload regular: %v", err)
	}
	_ = f.Close()
	if !info.Mode().IsRegular() || info.Size() != 5 {
		t.Fatalf("info = %v size=%d", info.Mode(), info.Size())
	}
	if _, _, err := openRegularUpload(dir); err == nil {
		t.Fatal("opened directory")
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(reg, link); err == nil {
		if _, _, err := openRegularUpload(link); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("opened symlink: %v", err)
		}
	}
}
