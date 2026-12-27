//go:build windows

package node

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// openRegularUpload opens a regular file on Windows without following
// reparse points (symlinks/junctions) and validates the opened handle.
func openRegularUpload(path string) (*os.File, os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, err
	}
	h, err := windows.CreateFile(
		name,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, nil, err
	}
	fileType, err := windows.GetFileType(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, nil, err
	}
	var by windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &by); err != nil {
		_ = windows.CloseHandle(h)
		return nil, nil, err
	}
	if err := checkWindowsRegularHandle(fileType, by.FileAttributes); err != nil {
		_ = windows.CloseHandle(h)
		return nil, nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, nil, errors.New("attachment could not be opened")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, errors.New("attachment must be a regular file")
	}
	return f, info, nil
}

func checkWindowsRegularHandle(fileType, attrs uint32) error {
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("attachment must be a regular file (symlinks are not allowed)")
	}
	if fileType != windows.FILE_TYPE_DISK || attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return errors.New("attachment must be a regular file")
	}
	return nil
}
