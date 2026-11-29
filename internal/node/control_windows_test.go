package node

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestControlDirectoryDACL(t *testing.T) {
	dir := t.TempDir()
	if err := secureControlDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := checkControlDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "synthetic-state")
	if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkControlPeer(path); err != nil {
		t.Fatal(err)
	}
	// A protected ACL must not start inheriting access from a broader parent.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkControlDir(dir); err == nil {
		t.Fatal("accepted a directory accessible to everyone")
	}
}
