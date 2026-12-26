package log

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestLogRotation verifies size-triggered rotation, archive naming, and counters.
func TestLogRotation(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	cfg := logger.GetConfig()
	cfg.MaxSizeKB = 100
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	const messageSize = 5000
	const overhead = 100 // timestamp + level + framing
	largeData := strings.Repeat("x", messageSize)

	// Enough volume for at least two rotations
	messages := int((2 * sizeMultiplier * cfg.MaxSizeKB) / (messageSize + overhead))
	for i := range messages {
		logger.Info(fmt.Sprintf("msg%d:", i), largeData)
	}
	mustNoErr(t, logger.Flush(2*time.Second), "Flush")

	mustEventually(t, 2*time.Second, "rotation performed", func() bool {
		return logger.state.TotalRotations.Load() > 0
	})

	entries, err := os.ReadDir(tmpDir)
	mustNoErr(t, err, "ReadDir")

	archives := 0
	hasActive := false
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "log.log":
			hasActive = true
		// Archive pattern: log_YYMMDD_HHMMSS[_N].log
		case strings.HasPrefix(name, "log_") && strings.HasSuffix(name, ".log"):
			archives++
		default:
			t.Errorf("unexpected file in log directory: %s", name)
		}
	}

	isTrue(t, hasActive, "active log file must exist after rotation")
	if archives == 0 {
		t.Error("no archive files produced")
	}
	// Rotation resets the size counter, so the active file must be below the limit
	if size := logger.state.CurrentSize.Load(); size > cfg.MaxSizeKB*sizeMultiplier {
		t.Errorf("active file exceeds MaxSizeKB: %d bytes", size)
	}
}

// TestRotationDisabled verifies MaxSizeKB=0 suppresses rotation entirely.
func TestRotationDisabled(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	cfg := logger.GetConfig()
	cfg.MaxSizeKB, cfg.MaxTotalSizeKB = 0, 0 // a total needs a rotation size
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	data := strings.Repeat("y", 5000)
	for range 20 {
		logger.Info(data)
	}
	mustNoErr(t, logger.Flush(2*time.Second), "Flush")

	equal(t, logger.state.TotalRotations.Load(), uint64(0), "TotalRotations")
	equal(t, countLogFiles(t, tmpDir), 1, "log file count")
}

// TestDiskSpaceManagement verifies total-size enforcement deletes oldest archives first.
func TestDiskSpaceManagement(t *testing.T) {
	logger, tmpDir := newTestLogger(t)
	mustNoErr(t, logger.Stop(), "Stop") // the test runs the check, not the processor beside it

	// Five archives, 2000 bytes each, oldest last
	const archives = 5
	for i := range archives {
		path := filepath.Join(tmpDir, fmt.Sprintf("log_26010%d_000000.log", i+1))
		mustNoErr(t, os.WriteFile(path, []byte(strings.Repeat("a", 2000)), 0644), "WriteFile")
		old := time.Now().Add(-time.Duration(i+1) * 24 * time.Hour)
		mustNoErr(t, os.Chtimes(path, old, old), "Chtimes")
	}

	cfg := logger.GetConfig()
	cfg.MaxSizeKB = 1
	cfg.MaxTotalSizeKB = 1 // 1000 bytes; 10000 present
	cfg.MinDiskFreeKB = 0  // isolate the total-size branch
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	isTrue(t, logger.performDiskCheck(), "performDiskCheck must succeed after cleanup")
	isTrue(t, logger.state.DiskStatusOK.Load(), "DiskStatusOK")

	// Freeing 9000 bytes requires all five archives; the active file is never eligible
	equal(t, countLogFiles(t, tmpDir), 1, "remaining log files")
	equal(t, logger.state.TotalDeletions.Load(), uint64(archives), "TotalDeletions")

	entries, err := os.ReadDir(tmpDir)
	mustNoErr(t, err, "ReadDir")
	equal(t, entries[0].Name(), "log.log", "surviving file")
}

// Between two readings of the directory the total is a guess: what was read and
// what this logger wrote since. A quarter of the room left by the first asks for
// another, which sees what others wrote, and files are deleted on a reading alone.
func TestDirectoryIsReadAgainBeforeTheTotalIsPassed(t *testing.T) {
	logger, tmpDir := newTestLogger(t)
	mustNoErr(t, logger.Stop(5*time.Second), "Stop") // the test runs the check, not the processor beside it
	mustNoErr(t, logger.ApplyConfigString("max_size_kb=1", "max_total_size_kb=1", "min_disk_free_kb=0"), "ApplyConfigString")
	write := func(name string, size int) {
		mustNoErr(t, os.WriteFile(filepath.Join(tmpDir, name), make([]byte, size), 0600), name)
	}
	check := func(wrote, size int64, deleted uint64, ctx string) {
		t.Helper()
		logger.dir.wrote += wrote
		isTrue(t, logger.performDiskCheck(), ctx)
		equal(t, logger.dir.size, size, ctx+": last reading, less what was deleted")
		equal(t, logger.state.TotalDeletions.Load(), deleted, ctx+": deletions")
	}
	write("log_260101_000000.log", 600)
	check(0, 600, 0, "first check")
	write("log_260102_000000.log", 500) // another logger of the scope, unseen yet
	check(99, 600, 0, "under a quarter of the 400 bytes left")
	check(1, 500, 1, "a quarter written")
	check(900, 500, 1, "a guess over the total, a reading under it")
}

// TestCleanOldLogsInsufficient verifies the error path when nothing can be freed.
func TestCleanOldLogsInsufficient(t *testing.T) {
	logger, _ := newTestLogger(t)

	// Only the active file exists, and it is excluded from deletion
	_, err := logger.cleanOldLogs(1000)
	errContains(t, err, "no old logs available to delete", "cleanOldLogs")
	_, err = logger.cleanOldLogs(0)
	noErr(t, err, "cleanOldLogs with no requirement")
}

// TestRetentionPolicy verifies age-based deletion spares recent and active files.
func TestRetentionPolicy(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	expired := filepath.Join(tmpDir, "log_260101_000000.log")
	mustNoErr(t, os.WriteFile(expired, []byte("old data"), 0644), "WriteFile expired")
	oldTime := time.Now().Add(-2 * time.Hour)
	mustNoErr(t, os.Chtimes(expired, oldTime, oldTime), "Chtimes")

	fresh := filepath.Join(tmpDir, "log_260102_000000.log")
	mustNoErr(t, os.WriteFile(fresh, []byte("new data"), 0644), "WriteFile fresh")

	cfg := logger.GetConfig()
	cfg.RetentionPeriodHrs = 1.0
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	mustNoErr(t, logger.cleanExpiredLogs(oldTime), "cleanExpiredLogs")

	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Errorf("expired file must be deleted, stat err: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("recent file must survive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "log.log")); err != nil {
		t.Errorf("active file must survive: %v", err)
	}
	equal(t, logger.state.TotalDeletions.Load(), uint64(1), "TotalDeletions")
}

// TestRetentionDisabled verifies a zero retention period is a no-op.
func TestRetentionDisabled(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	archive := filepath.Join(tmpDir, "log_260101_000000.log")
	mustNoErr(t, os.WriteFile(archive, []byte("data"), 0644), "WriteFile")
	old := time.Now().Add(-1000 * time.Hour)
	mustNoErr(t, os.Chtimes(archive, old, old), "Chtimes")

	// RetentionPeriodHrs defaults to 0
	mustNoErr(t, logger.cleanExpiredLogs(old), "cleanExpiredLogs")
	if _, err := os.Stat(archive); err != nil {
		t.Errorf("file must survive with retention disabled: %v", err)
	}
}

// TestLogDirAccounting verifies the directory reading takes every file with
// the extension under the extension scope.
func TestLogDirAccounting(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	const files, size = 3, 500
	for i := range files {
		path := filepath.Join(tmpDir, fmt.Sprintf("other_%d.log", i))
		mustNoErr(t, os.WriteFile(path, []byte(strings.Repeat("z", size)), 0644), "WriteFile")
	}
	// Non-matching extension must be excluded
	mustNoErr(t, os.WriteFile(filepath.Join(tmpDir, "notes.txt"), []byte("ignored"), 0644), "WriteFile txt")

	c := logger.GetConfig()
	c.CleanupScope = "extension"
	dirSize, count, err := logger.readLogDir(c)
	mustNoErr(t, err, "readLogDir")
	// The active file is present but empty
	equal(t, dirSize, int64(files*size), "size")
	equal(t, count, files+1, "count")

	// Missing directories are not an error condition
	c.Directory = filepath.Join(tmpDir, "absent")
	dirSize, count, err = logger.readLogDir(c)
	mustNoErr(t, err, "readLogDir on missing dir")
	equal(t, dirSize, int64(0), "size of missing dir")
	equal(t, count, 0, "count of missing dir")
}

// TestArchiveNaming verifies archive names carry the base name and never
// collide with a file already present in the directory.
func TestArchiveNaming(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	equal(t, logger.getStaticLogFilePath(), filepath.Join(tmpDir, "log.log"), "static path")

	ts := time.Now()
	first := logger.generateArchiveLogFileName(ts)
	isTrue(t, strings.HasPrefix(first, "log_"), "archive prefix")
	isTrue(t, strings.HasSuffix(first, ".log"), "archive extension")

	// Names are second-resolution; the counter disambiguates against files
	// already on disk, not against clock resolution
	mustNoErr(t, os.WriteFile(filepath.Join(tmpDir, first), []byte("archived"), 0644), "WriteFile archive")

	second := logger.generateArchiveLogFileName(ts)
	if second == first {
		t.Errorf("archive name collided with existing file: %s", second)
	}
	isTrue(t, strings.HasPrefix(second, "log_"), "archive prefix")
	isTrue(t, strings.HasSuffix(second, ".log"), "archive extension")
}

// By default size limits, cleanup and retention see only the logger's file
// and the archives it names: other names, per-run names and other programs'
// files sharing the directory survive.
func TestOwnScopeSparesOtherFiles(t *testing.T) {
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole = false
	c.EnableFile = true
	c.Directory = t.TempDir()
	c.Name = "app"
	c.RetentionPeriodHrs = 1
	mustNoErr(t, l.ApplyConfig(c), "apply") // not started: the test runs cleanup
	defer l.Shutdown()

	old := time.Now().Add(-2 * time.Hour)
	write := func(name string) {
		path := filepath.Join(c.Directory, name)
		mustNoErr(t, os.WriteFile(path, []byte("0123456789"), 0644), name)
		mustNoErr(t, os.Chtimes(path, old, old), name)
	}
	var own []string
	for range 3 { // the second and third archives take a counter
		name := l.generateArchiveLogFileName(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
		write(name)
		own = append(own, name)
	}
	// app_202611_260102_030405.log is the archive of a sibling named app_202611
	others := []string{"other.log", "other_260102_030405.log", "app-run2.log", "appx_260102_030405.log",
		"app_260102.log", "app_260102_030405_.log", "app_260102_03040x.log", "app_260102_030405.txt",
		"app_202611_260102_030405.log", "app_260102_030405_01.log"}
	for _, name := range others {
		write(name)
	}

	size, _, err := l.readLogDir(c)
	mustNoErr(t, err, "size")
	equal(t, size, int64(10*len(own)), "size counts the empty active file and the archives")
	mustNoErr(t, l.cleanExpiredLogs(old), "retention")
	for _, name := range own {
		_, err := os.Stat(filepath.Join(c.Directory, name))
		isTrue(t, os.IsNotExist(err), name+" expired")
	}
	_, err = l.cleanOldLogs(1)
	errContains(t, err, "no old logs", "other files are not candidates")
	for _, name := range others {
		_, err := os.Stat(filepath.Join(c.Directory, name))
		noErr(t, err, name+" kept")
	}
}

// The prefix scope adds, to the logger's own files, those that start with
// cleanup_prefix and carry the extension, as the per-run names of earlier
// runs do, and nothing else
func TestPrefixScopeTakesEarlierRuns(t *testing.T) {
	dir := t.TempDir()
	l, err := NewBuilder().Directory(dir).Name("session").Extension("jsonl").EnableFile(true).EnableConsole(false).
		CleanupScope("prefix").CleanupPrefix("run-").RetentionPeriodHrs(1).Build()
	mustNoErr(t, err, "Build") // not started: the test runs cleanup
	defer l.Shutdown()

	old := time.Now().Add(-2 * time.Hour)
	write := func(names ...string) {
		for _, name := range names {
			path := filepath.Join(dir, name)
			mustNoErr(t, os.WriteFile(path, []byte("0123456789"), 0644), name)
			mustNoErr(t, os.Chtimes(path, old, old), name)
		}
	}
	earlier := []string{"run-1.jsonl", "run-2_260102_030405.jsonl", "run-snap-1.jsonl", "session_260102_030405.jsonl"}
	others := []string{"dataset.jsonl", "run-1.log", "run-1.pprof", "rerun-1.jsonl"}
	write(earlier...)
	write(others...)

	size, _, err := l.readLogDir(l.getConfig())
	mustNoErr(t, err, "size")
	equal(t, size, int64(10*len(earlier)), "size counts the empty active file and the earlier runs")
	mustNoErr(t, l.cleanExpiredLogs(old), "retention")
	for _, name := range earlier {
		_, err := os.Stat(filepath.Join(dir, name))
		isTrue(t, os.IsNotExist(err), name+" expired")
	}
	for _, name := range append(others, "session.jsonl") {
		_, err := os.Stat(filepath.Join(dir, name))
		noErr(t, err, name+" kept")
	}
}

// A name that holds a dot, with no extension, is the logger's own all the
// same: its file and archives are counted and cleaned, nothing else is
func TestOwnScopeWithADottedNameAndNoExtension(t *testing.T) {
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole = false
	c.EnableFile = true
	c.Directory = t.TempDir()
	c.Name, c.Extension = "server.log", ""
	mustNoErr(t, l.ApplyConfig(c), "apply") // not started: the test runs cleanup
	defer l.Shutdown()
	for _, name := range []string{"server.log_260102_030405", "server.log.bak", "LICENSE", "other.txt"} {
		mustNoErr(t, os.WriteFile(filepath.Join(c.Directory, name), []byte("123"), 0600), name)
	}
	size, count, err := l.readLogDir(c)
	mustNoErr(t, err, "readLogDir")
	equal(t, size, int64(3), "the archive, beside the empty active file")
	equal(t, count, 2, "the active file and its archive")
	_, err = l.cleanOldLogs(3)
	mustNoErr(t, err, "cleanup")
	entries, err := os.ReadDir(c.Directory)
	mustNoErr(t, err, "ReadDir")
	equal(t, len(entries), 4, "the active file and the three foreign files")
}

// followLogger returns a started txt logger writing dir/app.log, and the
// diagnostics it reported
func followLogger(t *testing.T, maxKB int64) (*Logger, string, func() []string) {
	t.Helper()
	l := NewLogger()
	var mu sync.Mutex
	var diags []string
	l.SetErrorHandler(func(s string) { mu.Lock(); diags = append(diags, s); mu.Unlock() })
	c := DefaultConfig()
	c.EnableConsole = false
	c.EnableFile = true
	c.Directory = t.TempDir()
	c.Name = "app"
	c.Format = "txt"
	c.MaxSizeKB = maxKB
	c.MaxTotalSizeKB = 0
	c.MinDiskFreeKB = 0
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	mustNoErr(t, l.Start(), "Start")
	t.Cleanup(func() { _ = l.Shutdown() })
	return l, filepath.Join(c.Directory, "app.log"), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(diags)
	}
}

func logFlush(t *testing.T, l *Logger, msgs ...string) {
	t.Helper()
	for _, m := range msgs {
		l.Info(m)
	}
	mustNoErr(t, l.Flush(time.Second), "Flush")
}

// logProcessed logs without Flush, whose forced path check would mask the one under test
func logProcessed(t *testing.T, l *Logger, msgs ...string) {
	t.Helper()
	want := l.state.TotalLogsProcessed.Load() + uint64(len(msgs))
	for _, m := range msgs {
		l.Info(m)
	}
	mustEventually(t, time.Second, "records processed", func() bool { return l.state.TotalLogsProcessed.Load() >= want })
}

// replaceFile saves content the way vim, sed -i and perl -i do: a new file renamed over path
func replaceFile(t *testing.T, path, content string) {
	t.Helper()
	mustNoErr(t, os.WriteFile(path+".tmp", []byte(content), 0644), "write replacement")
	mustNoErr(t, os.Rename(path+".tmp", path), "replace")
}

func TestFollowsReplacedLogFile(t *testing.T) {
	l, path, _ := followLogger(t, 0)
	logFlush(t, l, "before")
	data, err := os.ReadFile(path)
	mustNoErr(t, err, "read")
	replaceFile(t, path, string(data)+"NOTE by user\n")
	time.Sleep(pathCheckInterval) // the next record is due a check
	logProcessed(t, l, "after")
	data, err = os.ReadFile(path)
	mustNoErr(t, err, "read")
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	mustEqual(t, len(lines), 3, "lines: "+string(data))
	contains(t, lines[0], "before", "kept by the editor")
	equal(t, lines[1], "NOTE by user", "note")
	contains(t, lines[2], "after", "appended after the note")
	equal(t, l.state.TotalReopens.Load(), uint64(1), "reopens")
}

// The rotation decision follows a replaced file instead of archiving it
func TestRotationFollowsReplacedLogFile(t *testing.T) {
	l, path, _ := followLogger(t, 1) // 1000 bytes
	for l.state.CurrentSize.Load() < 900 {
		logFlush(t, l, "fill-"+strings.Repeat("y", 10))
	}
	replaceFile(t, path, "")        // all content deleted
	pad := strings.Repeat("z", 120) // the first record after the edit crosses the stale size limit
	logProcessed(t, l, "a1"+pad, "a2"+pad, "a3"+pad)
	data, err := os.ReadFile(path)
	mustNoErr(t, err, "read")
	equal(t, strings.Count(string(data), pad), 3, "records after the edit: "+string(data))
	equal(t, l.state.TotalRotations.Load(), uint64(0), "rotations")
}

// Truncation leaves the tracked size stale; rotation must use the real size
func TestRotationAfterTruncateUsesFileSize(t *testing.T) {
	l, path, _ := followLogger(t, 2) // 2000 bytes
	for l.state.CurrentSize.Load() < 1800 {
		logFlush(t, l, "fill-"+strings.Repeat("y", 10))
	}
	mustNoErr(t, os.Truncate(path, 0), "truncate")
	logProcessed(t, l, "a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "a10")
	equal(t, l.state.TotalRotations.Load(), uint64(0), "rotations")
	fi, err := os.Stat(path)
	mustNoErr(t, err, "stat")
	equal(t, l.state.CurrentSize.Load(), fi.Size(), "tracked size")
}

// A file removed under the logger leaves nothing to archive, not a disabled logger
func TestRotateRemovedLogFile(t *testing.T) {
	l, path, _ := followLogger(t, 0)
	mustNoErr(t, l.Stop(5*time.Second), "Stop") // own the file state from the test goroutine
	mustNoErr(t, os.Remove(path), "rm")
	mustNoErr(t, l.rotateLogFile(), "rotate")
	isFalse(t, l.state.LoggerDisabled.Load(), "logger disabled")
	_, err := os.Stat(path)
	mustNoErr(t, err, "new active file")
}

// A rotation that cannot make its file ends nothing: records drop, counted,
// until the path opens again, and then reach the file
func TestFailedRotationIsTriedAgain(t *testing.T) {
	l, path, _ := followLogger(t, 1)
	logFlush(t, l, strings.Repeat("a", 600))
	dir := filepath.Dir(path)
	mustNoErr(t, os.Rename(dir, dir+".away"), "mv directory")
	l.Info(strings.Repeat("b", 600)) // over the size, and no directory to rotate in
	mustEventually(t, time.Second, "record dropped", func() bool { return l.Dropped() == 1 })
	mustNoErr(t, os.Rename(dir+".away", dir), "mv directory back")
	time.Sleep(rotateRetryInterval)
	logFlush(t, l, "after")
	data, err := os.ReadFile(path)
	mustNoErr(t, err, "read")
	isTrue(t, strings.Contains(string(data), "after"), "record written once the path opens")
	equal(t, l.Dropped(), uint64(1), "dropped")
}

// A file that could not be renamed is written on by another handle: what was
// known of it stays, so a line torn before is ended and its records are counted
func TestFailedRenameKeepsWhatIsKnownOfTheFile(t *testing.T) {
	l := NewLogger()
	l.SetErrorHandler(func(string) {})
	c := DefaultConfig()
	c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
	c.Name = strings.Repeat("n", 245) // its archive's name is too long for a file
	c.MaxSizeKB, c.MaxTotalSizeKB, c.MinDiskFreeKB = 1, 0, 0
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig") // not started: the test is the processor
	defer l.Shutdown()
	q := ownQueue(l, 1)
	first, second := strings.Repeat("a", 600), strings.Repeat("b", 600)
	l.sendLogRecord(newRecord(0, LevelInfo, []any{first}))
	l.processRecords(q, true)
	_, err := l.openFile().Write([]byte("torn"))
	mustNoErr(t, err, "fragment")
	l.watch.torn = true // as a write cut short leaves it

	l.sendLogRecord(newRecord(0, LevelInfo, []any{second})) // over the size
	l.processRecords(q, true)
	data, err := os.ReadFile(filepath.Join(c.Directory, logFileName(c)))
	mustNoErr(t, err, "read")
	equal(t, string(data), first+"\ntorn\n"+second+"\n", "file after the failed rotation")
	equal(t, l.watch.records, uint64(2), "records of the file")
}

// A rotation puts off no path check of the records behind it, however long they
// waited: a file moved away is followed as soon after it as at any time
func TestRotationKeepsToTheRecordsTime(t *testing.T) {
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
	c.MaxSizeKB = 1
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig") // not started: the test is the processor
	defer l.Shutdown()
	q := ownQueue(l, 1)
	stamp := time.Now().Add(-time.Minute) // as behind a long queue
	log := func(text string) {
		record := newRecord(0, LevelInfo, []any{text})
		record.TimeStamp = stamp
		l.sendLogRecord(record)
		l.processRecords(q, true)
	}
	log(strings.Repeat("a", 600))
	log(strings.Repeat("b", 600))
	equal(t, l.state.TotalRotations.Load(), uint64(1), "rotations")
	path := filepath.Join(c.Directory, "log.log")
	mustNoErr(t, os.Rename(path, path+".1"), "mv")
	stamp = stamp.Add(pathCheckInterval)
	log("after")
	equal(t, readLog(t, c.Directory), "after\n", "the path's new file")
}

// A line without its newline, as a process killed during a write leaves it, is
// ended before the first record, once; what Write writes is joined to it
func TestUnfinishedLineIsEndedBeforeARecord(t *testing.T) {
	for file, want := range map[string]string{
		"":             "one\ntwo\n",
		"whole\n":      "whole\none\ntwo\n",
		"whole\ntorn":  "whole\ntorn\none\ntwo\n",
		"frame, begun": "frame, begun and ended\none\ntwo\n",
	} {
		l := NewLogger()
		c := DefaultConfig()
		c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
		mustNoErr(t, os.WriteFile(filepath.Join(c.Directory, "log.log"), []byte(file), 0600), "earlier run")
		mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
		mustNoErr(t, l.Start(), "Start")
		if strings.HasPrefix(file, "frame") {
			l.Write(" and ended\n")
		}
		logFlush(t, l, "one")
		logFlush(t, l, "two")
		mustNoErr(t, l.Shutdown(5*time.Second), "Shutdown")
		equal(t, readLog(t, c.Directory), want, "log")
	}
}

// A record larger than the size limit, written into an empty file, leaves no
// empty archive behind
func TestOversizedRecordArchivesNoEmptyFile(t *testing.T) {
	l, path, _ := followLogger(t, 1)
	logFlush(t, l, strings.Repeat("a", 1500), "next")
	entries, err := os.ReadDir(filepath.Dir(path))
	mustNoErr(t, err, "ReadDir")
	equal(t, len(entries), 2, "the active file and one archive")
	for _, e := range entries {
		info, err := e.Info()
		mustNoErr(t, err, e.Name())
		isTrue(t, info.Size() > 0, e.Name()+" is not empty")
	}
}

// A reconfiguration restarts a processor whose last sync failed, as when a
// failed rotation left no file: the new directory is what recovers from it
func TestReconfigureAfterFailedSync(t *testing.T) {
	l, path, _ := followLogger(t, 1)
	logFlush(t, l, strings.Repeat("a", 600))
	dir := filepath.Dir(path)
	mustNoErr(t, os.Rename(dir, dir+".away"), "mv directory")
	l.Info(strings.Repeat("b", 600)) // over the size, and no directory to rotate in
	mustEventually(t, time.Second, "record dropped", func() bool { return l.Dropped() == 1 })
	moved := filepath.Join(t.TempDir(), "moved")
	mustNoErr(t, l.ApplyConfigString("directory="+moved), "reconfigure")
	logFlush(t, l, "after")
	data, err := os.ReadFile(filepath.Join(moved, "app.log"))
	mustNoErr(t, err, "read")
	contains(t, string(data), "after", "record in the new directory")
}

// Flush and Stop reattach a moved log path at once, as after logrotate's create
// mode; no record is processed in between, so only their check can reopen
func TestFlushAndStopReattachMovedLogFile(t *testing.T) {
	for name, barrier := range map[string]func(l *Logger) error{
		"flush": func(l *Logger) error { return l.Flush(time.Second) },
		"stop":  func(l *Logger) error { return l.Stop(5 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			l, path, _ := followLogger(t, 0)
			logFlush(t, l, "before")
			mustNoErr(t, os.Rename(path, path+".1"), "mv")
			mustNoErr(t, barrier(l), name)
			_, err := os.Stat(path)
			mustNoErr(t, err, "path recreated")
			equal(t, l.state.TotalReopens.Load(), uint64(1), "reopens")
		})
	}
}

// Cleanup never deletes the file being written, whatever it is now named
func TestCleanupSparesOpenFile(t *testing.T) {
	l, path, _ := followLogger(t, 0)
	logFlush(t, l, "before")
	mustNoErr(t, l.Stop(5*time.Second), "Stop") // own the file state from the test goroutine
	// An archive's name, so in scope: only being the open file spares it
	moved := filepath.Join(filepath.Dir(path), "app_260102_030405.log")
	mustNoErr(t, os.Rename(path, moved), "mv")
	old := time.Now().Add(-48 * time.Hour)
	mustNoErr(t, os.Chtimes(moved, old, old), "age")
	c := l.GetConfig()
	c.RetentionPeriodHrs = 1
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")

	_, err := l.cleanOldLogs(1)
	errContains(t, err, "no old logs", "size cleanup")
	mustNoErr(t, l.cleanExpiredLogs(old), "retention cleanup")
	_, err = os.Stat(moved)
	mustNoErr(t, err, "open file kept")
	equal(t, l.state.TotalDeletions.Load(), uint64(0), "deletions")
}

// An active file that alone exceeds the total, one record larger than it, is
// rotated out and deleted once the archives are gone: kept, it would stop
// every later record for good. The loss is reported and its records are
// counted as dropped.
func TestActiveFileOverTheTotalIsRotatedOut(t *testing.T) {
	l, path, diags := followLogger(t, 1)
	c := l.GetConfig()
	c.MaxTotalSizeKB = 1
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	logFlush(t, l, "an earlier record, rotated out before the large one")
	logFlush(t, l, strings.Repeat("a", 1500))
	mustNoErr(t, l.Stop(5*time.Second), "Stop") // own the file state from the test goroutine
	// Over the total too: freeing it leaves less to free than the check first asked
	archive := filepath.Join(filepath.Dir(path), "app_260102_030405.log")
	mustNoErr(t, os.WriteFile(archive, []byte(strings.Repeat("b", 2000)), 0644), "archive")
	isTrue(t, l.performDiskCheck(), "disk check")
	fi, err := os.Stat(path)
	mustNoErr(t, err, "active file")
	equal(t, fi.Size(), int64(0), "active file after the rotation")
	entries, err := os.ReadDir(filepath.Dir(path))
	mustNoErr(t, err, "ReadDir")
	equal(t, len(entries), 1, "files left, the active one alone")
	equal(t, l.Dropped(), uint64(1), "the deleted record counts as dropped")
	if d := diags(); len(d) != 1 || !strings.Contains(d[0], "rotated and deleted") || !strings.Contains(d[0], "1 records") {
		t.Errorf("diagnostics %q", d)
	}
}

// A live ApplyConfig keeps the disk state: only a processor's own check, as at
// its restart, lets records back into the file, and reports a disk still low
// as a new episode
func TestLiveApplyKeepsDiskState(t *testing.T) {
	l, path, diags := followLogger(t, 0)
	low := "min_disk_free_kb=1099511627776" // more than a volume has free
	mustNoErr(t, l.ApplyConfigString(low, "buffer_size=64"), "restart on a low disk")
	logFlush(t, l, "low") // processed after the new processor's check
	mustNoErr(t, l.ApplyConfigString("level=debug"), "live change")
	logFlush(t, l, "held")
	equal(t, l.Dropped(), uint64(2), "dropped across the live change")
	equal(t, len(diags()), 1, "reports of the episode")
	mustNoErr(t, l.ApplyConfigString("buffer_size=32"), "restart, still low")
	logFlush(t, l, "held again")
	equal(t, len(diags()), 2, "reports once the processor restarted")
	mustNoErr(t, l.ApplyConfigString("min_disk_free_kb=0", "buffer_size=64"), "restart, limit lifted")
	logFlush(t, l, "after")
	data, err := os.ReadFile(path)
	mustNoErr(t, err, "read")
	notContains(t, string(data), "held", "file while the disk is low")
	contains(t, string(data), "after", "file after the restart's check")
}

// A low disk stops the file alone: the console still shows the record, which
// counts as dropped for the file it missed
func TestLowDiskStopsTheFileNotTheConsole(t *testing.T) {
	l, path, _ := followLogger(t, 0)
	var console bytes.Buffer
	l.SetConsoleWriter(&console)
	c := l.GetConfig()
	c.EnableConsole = true
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	logFlush(t, l, "before")          // the processor ApplyConfig started has run its disk check
	l.state.DiskStatusOK.Store(false) // as when min_disk_free_kb is not met
	logFlush(t, l, "shown")
	data, err := os.ReadFile(path)
	mustNoErr(t, err, "read")
	isTrue(t, strings.Contains(console.String(), "shown"), "console got the record")
	isFalse(t, strings.Contains(string(data), "shown"), "file got the record")
	equal(t, l.Dropped(), uint64(1), "dropped")
}

// A file removed to free disk space is followed while records are dropped for
// that low space, so the unlinked inode is released
func TestFollowsRemovedLogFileWhileDiskLow(t *testing.T) {
	l, path, _ := followLogger(t, 0)
	logFlush(t, l, "before")
	l.state.DiskStatusOK.Store(false) // as when min_disk_free_kb is not met
	mustNoErr(t, os.Remove(path), "rm")
	time.Sleep(pathCheckInterval)
	l.Info("dropped")
	mustEventually(t, time.Second, "path recreated", func() bool { return l.state.TotalReopens.Load() == 1 })
	_, err := os.Stat(path)
	mustNoErr(t, err, "path")
}

// WriteLines looks at a low disk at each call, where a record is dropped until
// the next check: a caller trying again finds the room as soon as there is some
func TestWriteLinesFindsRoomAtOnce(t *testing.T) {
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
	c.MinDiskFreeKB = 1 << 40
	c.DiskCheckIntervalMs, c.EnableAdaptiveInterval = 60000, false
	l.SetErrorHandler(func(string) {})
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	mustNoErr(t, l.Start(), "Start")
	t.Cleanup(func() { _ = l.Shutdown() })
	for range 3 {
		errContains(t, l.WriteLines([]byte("refused\n")), "disk space low", "without room")
	}
	mustNoErr(t, l.ApplyConfigString("min_disk_free_kb=0"), "make room")
	mustNoErr(t, l.WriteLines([]byte("written\n")), "with room")
	equal(t, readLog(t, c.Directory), "written\n", "the file")
	equal(t, l.Dropped(), uint64(0), "dropped")
}
