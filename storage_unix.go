//go:build unix

package log

import (
	"os"
	"syscall"
)

// A FIFO planted at the log path must not block an open. The reopen and the
// read, see openLogPath and endsTorn, also refuse a symlink: the path may have
// been replaced, and a terminal opened to read could take the process over.
const (
	openFlags   = os.O_APPEND | os.O_CREATE | os.O_WRONLY | syscall.O_NONBLOCK
	reopenFlags = openFlags | syscall.O_NOFOLLOW
	readFlags   = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW | syscall.O_NOCTTY
)
