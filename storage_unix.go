//go:build unix

package log

import (
	"os"
	"syscall"
)

// A FIFO planted at the log path must not block the open; the reopen also
// refuses a symlink, the path may have been replaced. See openLogPath.
const (
	openFlags   = os.O_APPEND | os.O_CREATE | os.O_WRONLY | syscall.O_NONBLOCK
	reopenFlags = openFlags | syscall.O_NOFOLLOW
)
