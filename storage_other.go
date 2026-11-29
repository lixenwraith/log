//go:build !unix

package log

import "os"

// openFlags and reopenFlags open the log path; see openLogPath
const (
	openFlags   = os.O_APPEND | os.O_CREATE | os.O_WRONLY
	reopenFlags = openFlags
)
