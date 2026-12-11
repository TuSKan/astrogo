package file

import "syscall"

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION, written as a number
// because syscall does not name it and golang.org/x/sys is not a dependency.
const errSharingViolation = syscall.Errno(32)

// renameRetryErrors are the rename failures a promotion waits out: the two a
// destination held open without FILE_SHARE_DELETE produces. See
// [stagedWrite.promote].
var renameRetryErrors = []syscall.Errno{
	syscall.ERROR_ACCESS_DENIED,
	errSharingViolation,
}
