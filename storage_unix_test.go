//go:build linux || freebsd || darwin

package log

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// A symlink or FIFO planted at the log path is neither followed nor allowed to
// block the processor; a FIFO that opens is still not a regular file. The
// refusal is reported once.
func TestReopenRefusesNonRegularPath(t *testing.T) {
	plant := map[string]func(t *testing.T, path, target string){
		"symlink": func(t *testing.T, path, target string) {
			mustNoErr(t, os.WriteFile(target, nil, 0644), "target")
			mustNoErr(t, os.Symlink(target, path), "symlink")
		},
		"fifo": func(t *testing.T, path, _ string) {
			mustNoErr(t, syscall.Mkfifo(path, 0644), "mkfifo")
		},
		"fifo with a reader": func(t *testing.T, path, _ string) {
			mustNoErr(t, syscall.Mkfifo(path, 0644), "mkfifo")
			r, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			mustNoErr(t, err, "reader")
			t.Cleanup(func() { _ = r.Close() })
		},
	}
	for name, fn := range plant {
		t.Run(name, func(t *testing.T) {
			l, path, diags := followLogger(t, 0)
			logFlush(t, l, "before")
			target := filepath.Join(t.TempDir(), "target")
			mustNoErr(t, os.Remove(path), "rm")
			fn(t, path, target)
			logFlush(t, l, "after") // a blocked processor fails the Flush
			if data, err := os.ReadFile(target); err == nil {
				equal(t, len(data), 0, "bytes written through the symlink")
			}
			equal(t, l.state.TotalReopens.Load(), uint64(0), "reopens")
			if d := diags(); len(d) != 1 || !strings.Contains(d[0], "not reopened") || strings.Contains(d[0], ": log: ") {
				t.Errorf("diagnostics %q", d)
			}
		})
	}
}

// Files and directories the logger creates take file_mode, 0600 by default,
// directories with search added wherever it grants read; the umask applies
func TestFileModeSetsCreatedPermissions(t *testing.T) {
	umask := syscall.Umask(0)
	syscall.Umask(umask)
	for name, tc := range map[string]struct{ set, file, dir int64 }{
		"default": {0, 0o600, 0o700},
		"group":   {0o640, 0o640, 0o750},
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.EnableConsole = false
			c.EnableFile = true
			c.Directory = filepath.Join(t.TempDir(), "nested")
			c.MaxSizeKB, c.MaxTotalSizeKB, c.MinDiskFreeKB = 1, 0, 0
			if tc.set != 0 {
				c.FileMode = tc.set
			}
			l := NewLogger()
			mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
			mustNoErr(t, l.Start(), "Start")
			l.Info(strings.Repeat("a", 600))
			l.Info(strings.Repeat("b", 600)) // the rotation creates the second file
			mustNoErr(t, l.Shutdown(time.Second), "Shutdown")
			equal(t, l.state.TotalRotations.Load(), uint64(1), "rotations")
			entries, err := os.ReadDir(c.Directory)
			mustNoErr(t, err, "ReadDir")
			mustEqual(t, len(entries), 2, "files")
			for _, e := range entries {
				info, err := e.Info()
				mustNoErr(t, err, e.Name())
				equal(t, info.Mode().Perm(), os.FileMode(tc.file)&^os.FileMode(umask), e.Name())
			}
			info, err := os.Stat(c.Directory)
			mustNoErr(t, err, "Stat")
			equal(t, info.Mode().Perm(), os.FileMode(tc.dir)&^os.FileMode(umask), "directory")
		})
	}
}

// The first open refuses a symlink at the log path by default, and follows
// one with follow_symlinks on
func TestFirstOpenRefusesSymlinkUnlessOn(t *testing.T) {
	for name, follow := range map[string]bool{"follow": true, "refuse": false} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.EnableConsole = false
			c.EnableFile = true
			c.Directory = t.TempDir()
			c.FollowSymlinks = c.FollowSymlinks || follow
			target := filepath.Join(t.TempDir(), "target.log")
			mustNoErr(t, os.Symlink(target, filepath.Join(c.Directory, "log.log")), "symlink")
			l := NewLogger()
			err := l.ApplyConfig(c)
			defer l.Shutdown()
			_, statErr := os.Stat(target)
			if follow {
				mustNoErr(t, err, "ApplyConfig")
				mustNoErr(t, statErr, "target created through the symlink")
			} else {
				errContains(t, err, "log file", "ApplyConfig")
				isTrue(t, os.IsNotExist(statErr), "target untouched")
			}
		})
	}
}

// The first open neither blocks on a FIFO planted at the log path nor takes
// one that opens
func TestApplyConfigRefusesFIFO(t *testing.T) {
	for name, reader := range map[string]bool{"fifo": false, "fifo with a reader": true} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.EnableConsole = false
			c.EnableFile = true
			c.Directory = t.TempDir()
			path := filepath.Join(c.Directory, "log.log")
			mustNoErr(t, syscall.Mkfifo(path, 0644), "mkfifo")
			if reader {
				r, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
				mustNoErr(t, err, "reader")
				t.Cleanup(func() { _ = r.Close() })
			}
			errContains(t, NewLogger().ApplyConfig(c), "log file", "ApplyConfig")
		})
	}
}

// The flush tick syncs only a file written since its last successful sync, so
// an idle logger makes no fsync calls. A pipe stands in for the file: it
// refuses fsync, so each attempt is reported.
func TestFlushTickSyncsOnlyAfterAWrite(t *testing.T) {
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole = false
	c.EnableFile = true
	c.Directory = t.TempDir()
	mustNoErr(t, l.ApplyConfig(c), "apply") // not started: the test is the processor
	defer l.Shutdown()
	r, w, err := os.Pipe()
	mustNoErr(t, err, "pipe")
	defer r.Close()
	defer w.Close()
	attempts := 0
	l.SetErrorHandler(func(msg string) {
		if strings.Contains(msg, "failed to sync") {
			attempts++
		}
	})
	file := l.state.CurrentFile.Swap(w)
	defer l.state.CurrentFile.Store(file)
	timers := l.setupProcessingTimers()
	defer l.stopProcessingTimers(timers)
	armed := func(want bool, ctx string) {
		t.Helper()
		timers.flushArmed = false // as when the timer has fired
		l.armFlush(timers)
		equal(t, timers.flushArmed, want, ctx)
	}

	l.handleFlushTick()
	equal(t, attempts, 0, "idle tick")
	armed(false, "timer of an idle logger")
	l.watch.checkedAt = time.Now().Add(time.Hour) // a path check would reopen the log path
	l.processLogRecord(newRecord(l.getFlags(), LevelInfo, []any{"written"}))
	l.writeBatch()
	armed(true, "timer after a write")
	l.handleFlushTick()
	l.handleFlushTick()
	equal(t, attempts, 2, "a failed sync is tried again")
	armed(true, "timer after a failed sync")
	l.state.CurrentFile.Store(file)
	l.handleFlushTick()
	armed(false, "timer after a sync")
	l.state.CurrentFile.Store(w)
	l.handleFlushTick()
	equal(t, attempts, 2, "a successful sync ends the attempts")
}

// A write is synced a flush interval after it, also by a periodic sync turned
// on only then. A pipe stands in for the file: it refuses fsync, so each
// attempt is reported.
func TestPeriodicSyncFollowsAWrite(t *testing.T) {
	r, w, err := os.Pipe()
	mustNoErr(t, err, "pipe")
	defer r.Close()
	defer w.Close()
	synctest.Test(t, func(t *testing.T) {
		l := NewLogger()
		c := DefaultConfig()
		c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
		mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
		var attempts atomic.Int64
		l.SetErrorHandler(func(msg string) {
			if strings.Contains(msg, "failed to sync") {
				attempts.Add(1)
			}
		})
		file := l.state.CurrentFile.Swap(w)
		l.watch.checkedAt = time.Now().Add(time.Hour) // a path check would reopen the log path
		mustNoErr(t, l.Start(), "Start")
		interval := time.Duration(c.FlushIntervalMs) * time.Millisecond
		synctest.Sleep(10 * interval)
		equal(t, attempts.Load(), int64(0), "attempts before a write")
		l.Info("written")
		synctest.Sleep(interval)
		equal(t, attempts.Load(), int64(1), "attempts an interval after it")
		synctest.Sleep(2 * interval)
		equal(t, attempts.Load(), int64(3), "a failed sync is tried every interval")
		mustNoErr(t, l.ApplyConfigString("enable_periodic_sync=false"), "off")
		synctest.Sleep(10 * interval)
		equal(t, attempts.Load(), int64(3), "attempts while off")
		mustNoErr(t, l.ApplyConfigString("enable_periodic_sync=true"), "on")
		synctest.Sleep(interval)
		equal(t, attempts.Load(), int64(4), "attempts once on, with no further record")
		l.state.CurrentFile.Store(file)
		mustNoErr(t, l.Shutdown(time.Second), "Shutdown")
	})
}

// Under a directory closed to the user the absolute path fails where the
// relative one works: the directory stays as given and the log is written
func TestDirectoryStaysAsGivenUnderAClosedDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; directory permissions are not enforced")
	}
	closed := filepath.Join(t.TempDir(), "closed")
	mustNoErr(t, os.MkdirAll(filepath.Join(closed, "work"), 0o700), "mkdir")
	t.Chdir(filepath.Join(closed, "work"))
	mustNoErr(t, os.Chmod(closed, 0), "close the directory above")
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	l := NewLogger()
	c := DefaultConfig() // directory ./log
	c.EnableConsole = false
	c.EnableFile = true
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	mustNoErr(t, l.Start(), "Start")
	t.Cleanup(func() { _ = l.Shutdown() })
	equal(t, l.GetConfig().Directory, c.Directory, "directory in force")
	l.Info("written")
	mustNoErr(t, l.Flush(time.Second), "Flush")
	contains(t, readLog(t, "log"), "written", "record under the working directory")
}

// ownFile gives an unstarted txt logger file to write: the test is its processor
func ownFile(t *testing.T, file *os.File) *Logger {
	t.Helper()
	l := NewLogger()
	c := DefaultConfig()
	c.EnableConsole, c.EnableFile = false, true
	c.Directory = t.TempDir()
	c.Format, c.ShowTimestamp, c.ShowLevel = "txt", false, false
	c.MaxSizeKB, c.MaxTotalSizeKB, c.MinDiskFreeKB = 0, 0, 0
	c.InternalErrorsToStderr = false
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	own := l.state.CurrentFile.Swap(file)
	l.watch.checkedAt = time.Now().Add(time.Hour) // a path check would reopen the log path
	t.Cleanup(func() { l.state.CurrentFile.Store(own); _ = l.Shutdown() })
	return l
}

// Records queued together reach the file in one write, up to a count and a
// size, a lone one in its own. A datagram socket stands in for the file: it
// keeps the bounds of each write.
func TestQueuedRecordsShareAWrite(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	mustNoErr(t, err, "socketpair")
	w, r := os.NewFile(uintptr(fds[0]), "w"), os.NewFile(uintptr(fds[1]), "r")
	defer w.Close()
	defer r.Close()
	l := ownFile(t, w)
	q := ownQueue(l, 1000)
	buf := make([]byte, 1<<17)
	for _, tc := range []struct{ size, queued, first int }{{10, 1, 1}, {10, 100, 100}, {10, batchRecords + 1, batchRecords}, {batchBytes / 4, 5, 4}} {
		record := strings.Repeat("r", tc.size-1)
		for range tc.queued {
			l.sendLogRecord(newRecord(l.getFlags(), LevelInfo, []any{record}))
		}
		l.processRecords(q, true)
		for left, want := tc.queued, tc.first; left > 0; left, want = left-want, left-want {
			n, err := r.Read(buf)
			mustNoErr(t, err, "read")
			mustEqual(t, strings.Count(string(buf[:n]), record+"\n"), want, "records of one write")
		}
	}
}

// The end of the log is read through its path, where something else may stand
// by now: another file is not believed, a symlink not followed, a FIFO not
// waited for
func TestOnlyTheLogItselfIsReadForItsEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		log   string
		plant func(path string) error
		torn  bool
	}{
		"itself":       {"unended", func(path string) error { return os.Rename(path+".1", path) }, true},
		"another file": {"ended.\n", func(path string) error { return os.WriteFile(path, []byte("unended"), 0600) }, false},
		"symlink":      {"unended", func(path string) error { return os.Symlink(path+".1", path) }, false},
		"FIFO":         {"unended", func(path string) error { return syscall.Mkfifo(path, 0600) }, false},
	} {
		path := filepath.Join(t.TempDir(), "log")
		mustNoErr(t, os.WriteFile(path, []byte(tc.log), 0600), "write")
		file, err := os.OpenFile(path, openFlags, 0)
		mustNoErr(t, err, "open")
		mustNoErr(t, os.Rename(path, path+".1"), "mv")
		mustNoErr(t, tc.plant(path), "plant")
		equal(t, endsTorn(file), tc.torn, name)
		noErr(t, file.Close(), "close")
	}
}

// What a write cut short left, as by a full disk, follows once there is room:
// each record is in the file once and whole, wherever the cut falls, or whole in
// what was emptied or opened to make the room. Without room the records not
// whole are dropped, each counted. The next one has a line of its own, or is one
// of Write's and stays as given.
func TestShortWriteLosesOnlyWhatFindsNoRoom(t *testing.T) {
	var limit syscall.Rlimit
	mustNoErr(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit), "limit")
	free := limit
	setRoom := func(l syscall.Rlimit) { noErr(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &l), "set limit") }
	defer setRoom(free)

	records := []string{"one\n", "two\n", "three\n"}
	for _, before := range []string{"", "whole\n", "whole\ntorn"} {
		full := before
		if strings.HasSuffix(before, "torn") {
			full += "\n"
		}
		earlier := strings.Count(full, "\n")
		full += strings.Join(records, "")
		for size := len(before); size <= len(full); size++ {
			for i := range 8 {
				room, raw := []string{"none", "made", "made by emptying", "in another file"}[i%4], i >= 4
				path := filepath.Join(t.TempDir(), "log")
				read := func() string {
					data, err := os.ReadFile(path)
					noErr(t, err, "read")
					return string(data)
				}
				mustNoErr(t, os.WriteFile(path, []byte(before), 0600), "file")
				file, err := os.OpenFile(path, openFlags, 0)
				mustNoErr(t, err, "open")
				l := ownFile(t, file)
				cut, told := full, 0
				l.SetErrorHandler(func(string) { // after the failed write, before what is left is tried
					cut, told = read(), told+1
					switch room {
					case "none":
						return
					case "made by emptying":
						noErr(t, os.Truncate(path, 0), "truncate")
					case "in another file": // as when the disk check rotates
						path += ".2"
						other, err := os.OpenFile(path, openFlags, 0600)
						noErr(t, err, "open")
						l.state.CurrentFile.Store(other)
						noErr(t, file.Close(), "close")
					}
					setRoom(free)
				})
				q := ownQueue(l, 4)
				for _, record := range records {
					l.sendLogRecord(newRecord(l.getFlags(), LevelInfo, []any{strings.TrimSpace(record)}))
				}
				limit.Cur = 0
				for range size {
					limit.Cur++ // its type is not the same everywhere
				}
				setRoom(limit)
				l.processRecords(q, true)
				setRoom(free)

				whole := max(strings.Count(cut, "\n")-earlier, 0)
				dropped, want := 0, full
				switch {
				case room == "none":
					dropped, want = len(records)-whole, cut
				case room != "made" && cut != full:
					want = strings.Join(records[whole:], "")
				}
				equal(t, told == 1, cut != full, "a failed write is told once")
				equal(t, !l.load.since.IsZero(), cut != full, "and followed by a disk check")
				equal(t, l.Dropped(), uint64(dropped), "records dropped")
				equal(t, l.state.TotalLogsProcessed.Load(), uint64(len(records)-dropped), "records whole in the file")
				flags := l.getFlags()
				if raw {
					flags = FlagRaw
				} else if want != "" && !strings.HasSuffix(want, "\n") {
					want += "\n"
				}
				want += "after"
				if !raw {
					want += "\n"
				}
				l.sendLogRecord(newRecord(flags, LevelInfo, []any{"after"}))
				l.processRecords(q, true)
				equal(t, read(), want, fmt.Sprintf("%q cut to %d bytes, room %s, raw %v", full, size, room, raw))
				noErr(t, l.openFile().Close(), "close")
			}
		}
	}
}

// An answer of WriteLines is what the file holds, wherever a full disk cuts the
// write: nil and every line whole, or an error and none of them, which a second
// call then writes. A line an earlier process left torn is ended first, and
// lines refused count as no drop.
func TestWriteLinesAnswersForWhatTheFileHolds(t *testing.T) {
	var limit syscall.Rlimit
	mustNoErr(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit), "limit")
	free := limit
	setRoom := func(l syscall.Rlimit) { noErr(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &l), "set limit") }
	defer setRoom(free)

	const data = "one\ntwo\nthree\n"
	for _, before := range []string{"", "whole\n", "whole\ntorn"} {
		ended := before
		if strings.HasSuffix(before, "torn") {
			ended += "\n"
		}
		for size := len(before); size <= len(ended+data); size++ {
			ctx := fmt.Sprintf("%q cut to %d bytes", ended+data, size)
			l := NewLogger()
			c := DefaultConfig()
			c.EnableConsole, c.EnableFile, c.Directory = false, true, t.TempDir()
			path := filepath.Join(c.Directory, "log.log")
			mustNoErr(t, os.WriteFile(path, []byte(before), 0o600), "file")
			mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
			mustNoErr(t, l.Start(), "Start")
			limit.Cur = 0
			for range size {
				limit.Cur++ // its type is not the same everywhere
			}
			setRoom(limit)
			err := l.WriteLines([]byte(data))
			setRoom(free)
			got := readLog(t, c.Directory)
			if err != nil {
				isTrue(t, got == before || got == ended, ctx+": the file after a refusal")
				mustNoErr(t, l.WriteLines([]byte(data)), ctx+": with room")
				got = readLog(t, c.Directory)
			}
			equal(t, err == nil, size == len(ended+data), ctx+": taken at once")
			equal(t, got, ended+data, ctx)
			equal(t, l.Dropped(), uint64(0), ctx+": dropped")
			mustNoErr(t, l.Shutdown(time.Second), "Shutdown")
		}
	}
}
