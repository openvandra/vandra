package node

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess is FILE_ALL_ACCESS, also spelled FA in SDDL.
const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff

// Windows AF_UNIX enforces directory ACLs, unlike Go's Unix mode bits on
// Windows. Use an inheritable, protected DACL allowing only this user, even
// for a custom --dir outside the profile. The client checks it before dialing.
// https://devblogs.microsoft.com/commandline/af_unix-comes-to-windows/
func secureControlDir(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !ownedBy(owner, user.User.Sid) {
		return errors.New("node: state directory must be owned by the current user")
	}
	private, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := private.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func checkControlDir(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if !ownedBy(owner, user.User.Sid) || dacl == nil || dacl.AceCount != 1 || control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("node: state directory is not private to the current user")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return err
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != fileAllAccess || ace.Header.AceFlags != windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE || !windows.EqualSid((*windows.SID)(unsafe.Pointer(&ace.SidStart)), user.User.Sid) {
		return errors.New("node: state directory is not private to the current user")
	}
	return nil
}

type controlListener struct {
	net.Listener
	dir       string
	path      string
	info      os.FileInfo
	lock      *dirLock
	closeOnce sync.Once
}

func (l *controlListener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		err = l.Listener.Close()
		if l.lock != nil {
			_ = l.lock.Close()
		}
	})
	return err
}

func bindControl(path string) (net.Listener, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return &controlListener{Listener: ln, dir: filepath.Dir(path), path: path}, nil
}

func checkControlUID(net.Conn, int) error { return nil }

func checkControlPeer(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !ownedBy(owner, user.User.Sid) {
		return errors.New("node: control socket must be owned by the current user")
	}
	return nil
}

// ownedBy accepts the user or, for what an elevated process of a member of
// Administrators creates, that group: such a token's default owner is
// BUILTIN\Administrators, and its members can take any object anyway.
func ownedBy(owner, user *windows.SID) bool {
	return windows.EqualSid(owner, user) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}
