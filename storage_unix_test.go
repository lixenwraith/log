//go:build linux || freebsd || darwin

package log

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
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
			time.Sleep(fileCheckInterval + 5*time.Millisecond)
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

	l.handleFlushTick()
	equal(t, attempts, 0, "idle tick")
	stamp := time.Now()
	l.watch.lastCheck = stamp // a due path check would reopen the log path
	l.processLogRecord(logRecord{Flags: l.getFlags(), TimeStamp: stamp, Level: LevelInfo, Args: []any{"written"}})
	l.handleFlushTick()
	l.handleFlushTick()
	equal(t, attempts, 2, "a failed sync is tried again")
	l.state.CurrentFile.Store(file)
	l.handleFlushTick()
	l.state.CurrentFile.Store(w)
	l.handleFlushTick()
	equal(t, attempts, 2, "a successful sync ends the attempts")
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
