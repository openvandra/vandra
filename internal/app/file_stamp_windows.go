package app

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileBasicInfo is FILE_BASIC_INFO, as GetFileInformationByHandleEx fills
// it for FileBasicInfo.
type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

// fileStamp is what tells the file f opened apart from another put in its
// place (its volume's serial number and its file index), and from itself
// changed in place with its time of change put back (its change time).
func fileStamp(f *os.File, _ os.FileInfo) (fileID, bool) {
	h := windows.Handle(f.Fd())
	var by windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &by) != nil {
		return fileID{}, false
	}
	var basic fileBasicInfo
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil {
		return fileID{}, false
	}
	return fileID{
		Dev:    uint64(by.VolumeSerialNumber),
		Inode:  uint64(by.FileIndexHigh)<<32 | uint64(by.FileIndexLow),
		Change: basic.ChangeTime,
	}, true
}
