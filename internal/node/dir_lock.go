package node

import "errors"

// ownerLockName is the persistent lock file inside a Node's state directory.
// Writers hold an exclusive OS lock on it for their entire lifetime and never
// unlink it, so aliases resolve to the same inode and a crash releases it.
const ownerLockName = "owner.lock"

var (
	// ErrDirLocked reports that another process holds the directory lock.
	ErrDirLocked = errors.New("node: another Node is running")
	// ErrLegacyOwner reports that an older process without a directory lock
	// is still answering on the directory's control socket.
	ErrLegacyOwner = errors.New("node: another Node is running without a directory lock")
	// ErrInvalidDir reports that the state directory or its lock file failed
	// ownership, type, or link checks.
	ErrInvalidDir = errors.New("node: invalid state directory")
	// ErrDirMoved reports that the user-supplied directory path no longer
	// resolves to the directory held by this lock.
	ErrDirMoved = errors.New("node: state directory path changed")
)
