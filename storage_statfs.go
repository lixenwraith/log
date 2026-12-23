//go:build linux || darwin || freebsd || dragonfly || aix

package log

import "syscall"

// getDiskFreeSpace retrieves available disk space for the given path
func (l *Logger) getDiskFreeSpace(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, fmtErrorf("failed to get disk stats for '%s': %w", path, err)
	}
	// Field types differ between platforms
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
