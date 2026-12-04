package main

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Node-hosted providers live under the control directory's owner-only DACL.
// Check the opened handles so a path replacement cannot bypass ownership.
func openExitProviderFile(path string, _ bool) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	reject := func(err error) (*os.File, error) { _ = f.Close(); return nil, err }
	info, err := f.Stat()
	if err != nil {
		return reject(err)
	}
	if !info.Mode().IsRegular() {
		return reject(errors.New("exit provider must be a regular file"))
	}
	if err := privateExitHandle(f); err != nil {
		return reject(err)
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return reject(err)
	}
	err = privateExitHandle(parent)
	_ = parent.Close()
	if err != nil {
		return reject(err)
	}
	return f, nil
}

func privateExitHandle(f *os.File) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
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
	refused := errors.New("exit provider files and directories must be private to the current user")
	if !(windows.EqualSid(owner, user.User.Sid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) || dacl == nil || dacl.AceCount != 1 {
		return refused
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return err
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || !windows.EqualSid((*windows.SID)(unsafe.Pointer(&ace.SidStart)), user.User.Sid) {
		return refused
	}
	return nil
}
