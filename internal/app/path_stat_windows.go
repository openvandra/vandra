package app

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// absentErrors say, too, that there is nothing at a path: a drive with no
// disk in it or a share that is not there holds nothing, and a name Windows
// does not take names nothing.
var absentErrors = []error{windows.ERROR_DIRECTORY, windows.ERROR_NOT_READY, windows.ERROR_BAD_NET_NAME, windows.ERROR_INVALID_NAME}

// Stat by handle so SameFile never has to reopen a name to get its ID.
func pathAttributes(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func pathStat(path string) (os.FileInfo, error) {
	f, err := pathAttributes(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}

// linkCount needs the file open: without it, as for the entries of a
// listing, which would each have to be opened, the count is not told.
func linkCount(f *os.File, _ os.FileInfo) (uint64, bool) {
	if f == nil {
		return 0, false
	}
	var by windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &by)
	runtime.KeepAlive(f)
	return uint64(by.NumberOfLinks), err == nil
}

// blockedAlias checks what a drive letter stands for: a share, or a
// directory put in its place.
func (g *pathFilter) blockedAlias(path string, info os.FileInfo) bool {
	f, err := pathAttributes(path)
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	return err != nil || !os.SameFile(info, st) || g.blockedOpen(f, st)
}

const volumeNameNT = 2

// openedName is the path the system has for the open file f, a drive's or
// a share's.
func openedName(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	defer runtime.KeepAlive(f)
	name, err := finalPath(h, 0)
	if err == nil {
		return windowsFilesystemPath(name), nil
	}
	// A volume the system gives no drive, as some RAM disks, has no such
	// name. One of a network's has, and is not taken for it.
	device, deviceErr := finalPath(h, volumeNameNT)
	if deviceErr != nil || networkDevice(device) {
		return "", err
	}
	return f.Name(), nil
}

func finalPath(h windows.Handle, flags uint32) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), flags)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	findFirstFileName = kernel32.NewProc("FindFirstFileNameW")
	findNextFileName  = kernel32.NewProc("FindNextFileNameW")
)

// maxLinkNames is NTFS's own bound on the names of a file.
const maxLinkNames = 1024

// linkNames are all the names of the open file f.
func linkNames(f *os.File) ([]string, error) {
	path, err := openedName(f)
	if err != nil {
		return nil, errors.New("the file has no name to look from")
	}
	name, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return nil, err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(name, &buf[0], uint32(len(buf))); err != nil {
		return nil, errors.New("the file's volume is not told")
	}
	volume := strings.TrimSuffix(windowsFilesystemPath(windows.UTF16ToString(buf)), `\`)
	n := uint32(len(buf))
	h, _, err := findFirstFileName.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, errors.New("the file's names are not told: " + err.Error())
	}
	defer func() { _ = windows.FindClose(windows.Handle(h)) }()
	names := []string{volume + windows.UTF16ToString(buf)}
	for len(names) <= maxLinkNames {
		n = uint32(len(buf))
		ok, _, err := findNextFileName.Call(h, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
		if ok == 0 {
			if errors.Is(err, syscall.ERROR_HANDLE_EOF) {
				return names, nil
			}
			return nil, errors.New("the file's names are not told: " + err.Error())
		}
		names = append(names, volume+windows.UTF16ToString(buf))
	}
	return nil, errors.New("the file has too many names")
}
