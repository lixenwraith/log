//go:build !unix

package log

import "os"

// openFlags and reopenFlags open the log path, see openLogPath; readFlags too,
// see endsTorn
const (
	openFlags   = os.O_APPEND | os.O_CREATE | os.O_WRONLY
	reopenFlags = openFlags
	readFlags   = os.O_RDONLY
)
