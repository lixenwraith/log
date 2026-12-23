package log

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// performSync syncs the current log file; a success clears the unsynced mark
func (l *Logger) performSync() error {
	if !l.getConfig().EnableFile {
		return nil
	}
	if file := l.openFile(); file != nil {
		if err := file.Sync(); err != nil {
			return fmtErrorf("failed to sync log file '%s': %w", file.Name(), err)
		}
		l.watch.unsynced = false
		return nil
	}
	return fmtErrorf("file output enabled without an open log file")
}

// openFile returns the file being written, nil when there is none
func (l *Logger) openFile() *os.File {
	file, _ := l.state.CurrentFile.Load().(*os.File)
	return file
}

// performDiskCheck cleans old logs until the size and free-space limits are
// met, and reports whether they are: while not, records skip the file
func (l *Logger) performDiskCheck() bool {
	ok := l.meetDiskLimits(l.getConfig())
	l.state.DiskStatusOK.Store(ok)
	if ok {
		l.state.DiskFullLogged.Store(false)
		l.load = diskLoad{since: time.Now()}
	}
	return ok
}

func (l *Logger) meetDiskLimits(c *Config) bool {
	dir := c.Directory
	maxTotal := c.MaxTotalSizeKB * sizeMultiplier
	minFree := c.MinDiskFreeKB * sizeMultiplier
	if !c.EnableFile || maxTotal <= 0 && minFree <= 0 {
		return true
	}

	freeSpace, err := l.getDiskFreeSpace(dir)
	if err != nil {
		l.internalLog("warning - failed to check free disk space for '%s': %v\n", dir, err)
		return false
	}
	spaceToFree := int64(0)
	if minFree > 0 && freeSpace < minFree {
		spaceToFree = minFree - freeSpace
	}
	overTotal := false // the total alone asks for the cleanup
	if maxTotal > 0 {
		dirSize, err := l.currentDirSize(c, maxTotal)
		if err != nil {
			l.internalLog("warning - failed to check log directory size for '%s': %v\n", dir, err)
			return false
		}
		if over := dirSize - maxTotal; over > 0 {
			overTotal = spaceToFree == 0
			spaceToFree = max(spaceToFree, over)
		}
	}
	if spaceToFree <= 0 {
		return true
	}

	freed, err := l.cleanOldLogs(spaceToFree)
	// Over the total with no archive left, the active file alone exceeds
	// it: one record larger than the total, or a total lowered under the
	// file. Rotated, it is an archive the cleanup takes; kept, it would
	// stop every record for good. What it held is lost, and counted.
	if size := l.state.CurrentSize.Load(); err != nil && overTotal && size > 0 {
		var lost uint64
		if l.openFile() == l.watch.counted {
			lost = l.watch.records
		}
		if l.rotateLogFile() == nil {
			// Every other file was taken or refused above: what is freed now is the rotated one
			var took int64
			if took, err = l.cleanOldLogs(spaceToFree - freed); took > 0 {
				l.internalLog("active log file rotated and deleted to meet max_total_size_kb: %d bytes, %d records of this run\n", size, lost)
				l.state.DroppedLogs.Add(lost)
				l.state.TotalDroppedLogs.Add(lost)
			}
		}
	}
	if err != nil {
		// Once an episode, to the host's handler and, as a record, to the
		// console: the file, which the low disk stops, could not take it
		if !l.state.DiskFullLogged.Swap(true) {
			l.internalLog("log directory full or disk space low, records are dropped: %v\n", err)
			if c.EnableConsole {
				l.sendLogRecord(newRecord(FlagDefault|FlagKV, LevelError, []any{
					"msg", "log directory full or disk space low, cleanup failed",
					"error", strings.TrimPrefix(err.Error(), "log: "),
				}))
			}
		}
		return false
	}
	l.updateEarliestFileTime()
	return true
}

// currentDirSize is what the total limit is held to. The directory is read again
// once this logger wrote a quarter of the room its last reading left, so that
// three more of the scope may write as fast, or half the check interval passed.
// Over the limit is thus always a fresh reading: no file is deleted on a guess.
func (l *Logger) currentDirSize(c *Config, limit int64) (int64, error) {
	d := &l.dir
	interval := time.Duration(c.DiskCheckIntervalMs) * time.Millisecond
	if d.wrote >= (limit-d.size)/4 || time.Since(d.read) > interval/2 {
		size, _, err := l.readLogDir(c)
		if err != nil {
			return 0, err
		}
		*d = dirUsage{read: time.Now(), size: size}
	}
	return d.size + d.wrote, nil
}

// readLogDir returns the total size and the number of the files
// matchesLogEntry selects, the active one included
func (l *Logger) readLogDir(c *Config) (size int64, files int, err error) {
	entries, err := os.ReadDir(c.Directory)
	if os.IsNotExist(err) {
		return 0, 0, nil
	} else if err != nil {
		return 0, 0, fmtErrorf("failed to read log directory '%s': %w", c.Directory, err)
	}
	for _, entry := range entries {
		if !matchesLogEntry(entry, c) {
			continue
		}
		files++
		if info, err := entry.Info(); err == nil {
			size += info.Size()
		}
	}
	return size, files, nil
}

// cleanOldLogs removes the oldest log files until required bytes are freed,
// and returns what it freed
func (l *Logger) cleanOldLogs(required int64) (int64, error) {
	c := l.getConfig()
	if !c.EnableFile || required <= 0 {
		return 0, nil
	}
	dir := c.Directory
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmtErrorf("failed to read log directory '%s' for cleanup: %w", dir, err)
	}

	staticLogName := logFileName(c)
	type logFileMeta struct {
		name    string
		modTime time.Time
		size    int64
	}
	active := l.openFileInfo()
	var logs []logFileMeta
	for _, entry := range entries {
		if !matchesLogEntry(entry, c) || entry.Name() == staticLogName {
			continue
		}
		info, errInfo := entry.Info()
		if errInfo != nil || os.SameFile(info, active) {
			continue
		}
		logs = append(logs, logFileMeta{name: entry.Name(), modTime: info.ModTime(), size: info.Size()})
	}

	if len(logs) == 0 {
		return 0, fmtErrorf("no old logs available to delete in '%s', needed %d bytes", dir, required)
	}

	sort.Slice(logs, func(i, j int) bool {
		if logs[i].modTime.Equal(logs[j].modTime) {
			return logs[i].name < logs[j].name
		}
		return logs[i].modTime.Before(logs[j].modTime)
	})

	var freedSpace int64
	for _, log := range logs {
		if freedSpace >= required {
			break
		}
		filePath := filepath.Join(dir, log.name)
		if err := os.Remove(filePath); err == nil {
			l.state.TotalDeletions.Add(1)
		} else if !errors.Is(err, fs.ErrNotExist) { // else another logger of the scope freed it
			l.internalLog("failed to remove old log file '%s': %v\n", filePath, err)
			continue
		}
		freedSpace += log.size
		l.dir.size -= log.size
	}

	if freedSpace < required {
		return freedSpace, fmtErrorf("could not free enough space in '%s': freed %d bytes, needed %d bytes", dir, freedSpace, required)
	}
	return freedSpace, nil
}

// updateEarliestFileTime scans the log directory for the oldest log file, for
// retention: without it nothing reads the time, and a rotation costs no scan
func (l *Logger) updateEarliestFileTime() {
	c := l.getConfig()
	if c.RetentionPeriodHrs <= 0 {
		return
	}
	entries, err := os.ReadDir(c.Directory)
	if err != nil {
		l.state.EarliestFileTime.Store(time.Time{})
		return
	}

	var earliest time.Time
	staticLogName := logFileName(c)
	for _, entry := range entries {
		if !matchesLogEntry(entry, c) || entry.Name() == staticLogName {
			continue
		}
		info, errInfo := entry.Info()
		if errInfo != nil {
			continue
		}
		if earliest.IsZero() || info.ModTime().Before(earliest) {
			earliest = info.ModTime()
		}
	}
	l.state.EarliestFileTime.Store(earliest)
}

// cleanExpiredLogs removes log files older than the retention period
func (l *Logger) cleanExpiredLogs(oldest time.Time) error {
	c := l.getConfig()
	dir := c.Directory
	rpDuration := time.Duration(c.RetentionPeriodHrs * float64(time.Hour))

	if !c.EnableFile || rpDuration <= 0 {
		return nil
	}
	cutoffTime := time.Now().Add(-rpDuration)
	if oldest.IsZero() || !oldest.Before(cutoffTime) {
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmtErrorf("failed to read log directory '%s' for retention cleanup: %w", dir, err)
	}

	staticLogName := logFileName(c)
	active := l.openFileInfo()
	for _, entry := range entries {
		if !matchesLogEntry(entry, c) || entry.Name() == staticLogName {
			continue
		}
		info, errInfo := entry.Info()
		if errInfo != nil || os.SameFile(info, active) {
			continue
		}
		if info.ModTime().Before(cutoffTime) {
			filePath := filepath.Join(dir, entry.Name())
			if err := os.Remove(filePath); err == nil {
				l.state.TotalDeletions.Add(1)
			} else if !errors.Is(err, fs.ErrNotExist) {
				l.internalLog("failed to remove expired log file '%s': %v\n", filePath, err)
			}
		}
	}

	return nil
}

// openFileInfo identifies the file being written; cleanup spares it under any
// name, as it may have been renamed since the last path check
func (l *Logger) openFileInfo() os.FileInfo {
	if file := l.openFile(); file != nil {
		if info, err := file.Stat(); err == nil {
			return info
		}
	}
	return nil
}

// logFileName is the active file's name: {name}.{ext}, or {name} alone
func logFileName(c *Config) string {
	if c.Extension == "" {
		return c.Name
	}
	return c.Name + "." + c.Extension
}

// getStaticLogFilePath returns the full path to the active log file
func (l *Logger) getStaticLogFilePath() string {
	c := l.getConfig()
	return filepath.Join(c.Directory, logFileName(c))
}

// fileExists includes directories and symlinks, which also occupy archive names
func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// generateArchiveLogFileName creates a second-resolution name for a rotated
// log, disambiguating with a counter when that name is already taken
func (l *Logger) generateArchiveLogFileName(timestamp time.Time) string {
	c := l.getConfig()

	suffix := ""
	if c.Extension != "" {
		suffix = "." + c.Extension
	}
	base := fmt.Sprintf("%s_%s", c.Name, timestamp.Format("060102_150405"))

	name := base + suffix
	for i := 1; fileExists(filepath.Join(c.Directory, name)); i++ {
		name = fmt.Sprintf("%s_%d%s", base, i, suffix)
	}
	return name
}

// openLogFile opens the configured log path, following a symlink there unless
// FollowSymlinks is off; then it refuses one, as a reopen does
func openLogFile(c *Config) (*os.File, error) {
	flags := reopenFlags
	if c.FollowSymlinks {
		flags = openFlags
	}
	file, _, err := openLogPath(filepath.Join(c.Directory, logFileName(c)), flags, os.FileMode(c.FileMode))
	return file, err
}

// dirMode is the mode of a directory the logger creates: fileMode with search
// added wherever it grants read, so 0600 makes 0700 and 0640 makes 0750
func dirMode(fileMode int64) os.FileMode {
	return os.FileMode(fileMode | (fileMode&0o444)>>2)
}

// openLogPath keeps only a regular file: a FIFO, a device or, opened with
// reopenFlags after a rotation or an external change, a symlink is refused
func openLogPath(path string, flags int, perm os.FileMode) (*os.File, os.FileInfo, error) {
	file, err := os.OpenFile(path, flags, perm)
	if err != nil {
		return nil, nil, fmtErrorf("failed to open/create log file '%s': %w", path, err)
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("not a regular file")
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, fmtErrorf("refused log file '%s': %w", path, err)
	}
	return file, info, nil
}

// endsTorn reports whether file, just opened, ends in a line without its
// newline, as a process killed during a write leaves. The handle that writes
// does not read, so the path is opened once more; whatever stops that, or
// another file there by now, answers no.
func endsTorn(file *os.File) bool {
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}
	reader, err := os.OpenFile(file.Name(), readFlags, 0)
	if err != nil {
		return false
	}
	defer reader.Close()
	// Grown meanwhile: another process is in the middle of a write
	if read, err := reader.Stat(); err != nil || !os.SameFile(info, read) || read.Size() != info.Size() {
		return false
	}
	var last [1]byte
	_, err = reader.ReadAt(last[:], info.Size()-1)
	return err == nil && last[0] != '\n'
}

// checkLogPath keeps the processor on its log path: a path that is gone or
// names another file (rename-on-save editors, sed -i, rm, mv) is opened afresh,
// and CurrentSize is read from the file either way. Processor goroutine only.
func (l *Logger) checkLogPath(now time.Time) {
	w := &l.watch
	w.checkedAt = now

	file := l.openFile()
	if file == nil {
		return
	}
	if w.file != file {
		info, err := file.Stat()
		if err != nil {
			w.file = nil
			return // unusable handle: the write reports it
		}
		w.file, w.info, w.path = file, info, l.getStaticLogFilePath()
	}

	pathInfo, err := os.Stat(w.path)
	if err == nil && os.SameFile(pathInfo, w.info) {
		l.state.CurrentSize.Store(pathInfo.Size())
		w.warned = false
		return
	}
	if errors.Is(err, fs.ErrPermission) {
		return // cannot tell: keep the open file
	}
	newFile, info, err := openLogPath(w.path, reopenFlags, os.FileMode(l.getConfig().FileMode))
	if err != nil {
		if !w.warned {
			w.warned = true
			l.internalLog("log path no longer names the open file, not reopened: %v\n", err)
		}
		return
	}
	l.state.CurrentFile.Store(newFile)
	if err := file.Close(); err != nil {
		l.internalLog("failed to close replaced log file: %v\n", err)
	}
	w.file, w.info, w.warned = newFile, info, false
	l.state.CurrentSize.Store(info.Size())
	l.state.TotalReopens.Add(1)
}

// rotateLogFile implements the rename-on-rotate strategy: it closes the
// current file, renames it with a timestamp and creates the static file anew.
// A failure ends nothing: a file that could not be renamed is opened again
// and written on, one that could not be created leaves none, and the next
// call, which the processor makes after rotateRetryInterval, tries again.
func (l *Logger) rotateLogFile() error {
	c := l.getConfig()
	currentPath := l.getStaticLogFilePath()

	currentFile := l.openFile()
	if currentFile == nil {
		// A failed rotation left none: create it
		newFile, info, err := openLogPath(currentPath, reopenFlags, os.FileMode(c.FileMode))
		if err != nil {
			return err
		}
		l.state.CurrentFile.Store(newFile)
		l.state.CurrentSize.Store(info.Size())
		l.state.TotalRotations.Add(1)
		return nil
	}

	// Closed before the rename, which Windows refuses for an open file
	if err := currentFile.Close(); err != nil {
		l.internalLog("failed to close log file before rotation: %v\n", err)
	}

	l.state.CurrentFile.Store((*os.File)(nil))
	l.watch.unsynced = false // nothing is open to sync

	archivePath := filepath.Join(c.Directory, l.generateArchiveLogFileName(time.Now()))
	renameErr := os.Rename(currentPath, archivePath)
	if errors.Is(renameErr, fs.ErrNotExist) {
		// Removed since the last path check: nothing to archive
		l.internalLog("log file '%s' was removed before rotation, nothing to archive\n", currentPath)
		renameErr = nil
	}

	// The static path: a new file once renamed, the same file when that failed
	newFile, info, err := openLogPath(currentPath, reopenFlags, os.FileMode(c.FileMode))
	if err != nil {
		return err
	}
	l.state.CurrentFile.Store(newFile)
	l.state.CurrentSize.Store(info.Size())
	if renameErr != nil && l.watch.counted == currentFile {
		l.watch.counted = newFile // the same file: its records and a torn line stay
	}
	if le, ok := renameErr.(*os.LinkError); ok {
		// Without the archive's name, which differs at each try
		return fmtErrorf("failed to rename log file '%s' to its archive, writing on in it: %w", currentPath, le.Err)
	} else if renameErr != nil {
		return renameErr
	}
	l.state.TotalRotations.Add(1)
	l.updateEarliestFileTime()
	return nil
}

// cleanupScopes are the name tests of cleanup_scope: which regular files
// cleanup, retention and the size limits manage. Every scope holds the files
// the logger itself makes, so its limits never miss its own output.
var cleanupScopes = map[string]func(name string, c *Config) bool{
	"own": func(name string, c *Config) bool { return isOwnLogName(name, c.Name, c.Extension) },
	"prefix": func(name string, c *Config) bool {
		return isOwnLogName(name, c.Name, c.Extension) ||
			strings.HasPrefix(name, c.CleanupPrefix) && hasExtension(name, c.Extension)
	},
	"extension": func(name string, c *Config) bool { return hasExtension(name, c.Extension) },
}

// matchesLogEntry selects the files of the configured cleanup scope
func matchesLogEntry(entry os.DirEntry, c *Config) bool {
	return entry.Type().IsRegular() && cleanupScopes[c.CleanupScope](entry.Name(), c)
}

// hasExtension reports whether name ends in .ext; every name carries an empty one
func hasExtension(name, ext string) bool {
	return ext == "" || strings.HasSuffix(name, "."+ext)
}

// isOwnLogName reports whether file is base's active file or an archive that
// generateArchiveLogFileName makes: base_YYMMDD_HHMMSS[_N], then the extension.
// N counts from 1 and never nears six digits, which is what a sibling named
// base_dddddd has in its place: the time of its own archive.
func isOwnLogName(file, base, ext string) bool {
	if ext != "" {
		var ok bool
		if file, ok = strings.CutSuffix(file, "."+ext); !ok {
			return false
		}
	}
	rest, ok := strings.CutPrefix(file, base)
	if !ok || rest == "" {
		return ok
	}
	if len(rest) < 14 || rest[0] != '_' || rest[7] != '_' || !isDigits(rest[1:7]) || !isDigits(rest[8:14]) {
		return false
	}
	rest = rest[14:]
	return rest == "" || len(rest) > 1 && len(rest) <= 6 && rest[0] == '_' && rest[1] != '0' && isDigits(rest[1:])
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
