//go:build !windows

package file

import "syscall"

// renameRetryErrors is empty off Windows: a POSIX rename replaces its
// destination whoever holds it open, so no failure of one is cured by waiting.
// See [stagedWrite.promote].
var renameRetryErrors []syscall.Errno
