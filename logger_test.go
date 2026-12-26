package log

import (
	"bytes"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestNewLogger verifies initial state of an unconfigured logger.
func TestNewLogger(t *testing.T) {
	logger := NewLogger()

	isFalse(t, logger.state.IsInitialized.Load(), "IsInitialized")
	isFalse(t, logger.state.LoggerDisabled.Load(), "LoggerDisabled")
	isFalse(t, logger.state.Started.Load(), "Started")
	isTrue(t, logger.state.ProcessorExited.Load(), "ProcessorExited")

	// A default formatter must exist to avoid nil dereference before ApplyConfig
	if logger.formatter.Load() == nil {
		t.Error("formatter not pre-initialized")
	}
	// Start before ApplyConfig must fail
	errContains(t, logger.Start(), "logger not initialized", "Start")
}

// TestApplyConfig verifies initialization and log file creation.
func TestApplyConfig(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	isTrue(t, logger.state.IsInitialized.Load(), "IsInitialized")
	if _, err := os.Stat(filepath.Join(tmpDir, "log.log")); err != nil {
		t.Errorf("active log file missing: %v", err)
	}
}

// TestApplyConfigRejection verifies invalid configs are rejected without
// mutating state, with errors that name the package once
func TestApplyConfigRejection(t *testing.T) {
	logger, _ := newTestLogger(t)
	before := *logger.GetConfig()

	errContains(t, logger.ApplyConfig(nil), "cannot be nil", "nil config")

	bad := logger.GetConfig()
	bad.Format = "yaml"
	err := logger.ApplyConfig(bad)
	errContains(t, err, "invalid format", "invalid format")
	notContains(t, err.Error(), ": log: ", "prefix repeated")
	notContains(t, logger.ApplyConfigString("level=verbose").Error(), ": log: ", "prefix repeated")

	mustEqual(t, *logger.GetConfig(), before, "config after rejected applies")
}

// A relative directory is resolved when the configuration is applied: after a
// chdir the logger still writes, and would clean, where it started
func TestDirectoryIsResolvedAtApply(t *testing.T) {
	t.Chdir(t.TempDir())
	start, err := os.Getwd()
	mustNoErr(t, err, "Getwd")
	l := NewLogger()
	c := DefaultConfig() // directory ./log
	c.EnableConsole = false
	c.EnableFile = true
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	mustNoErr(t, l.Start(), "Start")
	t.Cleanup(func() { _ = l.Shutdown() })
	equal(t, l.GetConfig().Directory, filepath.Join(start, "log"), "directory in force")

	t.Chdir(t.TempDir())
	mustNoErr(t, l.ApplyConfigString("level=debug"), "an override of the configuration in force")
	l.Info("after chdir")
	mustNoErr(t, l.Flush(time.Second), "Flush")
	contains(t, readLog(t, filepath.Join(start, "log")), "after chdir", "record in the first directory")
	_, err = os.Stat("log")
	isTrue(t, os.IsNotExist(err), "nothing made in the new working directory")
}

// A level above every record emits nothing and keeps the configuration valid
func TestSetLevelKeepsConfigValid(t *testing.T) {
	logger, _ := newTestLogger(t)
	logger.SetLevel(math.MaxInt64)
	isFalse(t, logger.Enabled(LevelError), "error record at the top level")
	mustNoErr(t, logger.ApplyConfigString("format=json"), "later override")
}

// TestApplyConfigString covers key-value overrides, error paths, and rollback.
func TestApplyConfigString(t *testing.T) {
	logger, _ := newTestLogger(t)
	// Dedicated directory target; never point a file-enabled logger at a shared path
	movedDir := filepath.Join(t.TempDir(), "moved")

	tests := []struct {
		name      string
		overrides []string
		wantErr   string
		wantKeys  string // of the refused settings, where every part of the error names one
		verify    func(t *testing.T, cfg *Config)
	}{
		{
			name:      "numeric level and directory",
			overrides: []string{"level=-4", "directory=" + movedDir, "format=json"},
			verify: func(t *testing.T, cfg *Config) {
				equal(t, cfg.Level, LevelDebug, "Level")
				equal(t, cfg.Directory, movedDir, "Directory")
				equal(t, cfg.Format, "json", "Format")
			},
		},
		{
			name:      "named level",
			overrides: []string{"level=warn"},
			verify:    func(t *testing.T, cfg *Config) { equal(t, cfg.Level, LevelWarn, "Level") },
		},
		{
			name:      "boolean values",
			overrides: []string{"enable_console=true", "enable_file=true", "show_timestamp=false", "follow_symlinks=true"},
			verify: func(t *testing.T, cfg *Config) {
				isTrue(t, cfg.EnableConsole, "EnableConsole")
				isTrue(t, cfg.EnableFile, "EnableFile")
				isFalse(t, cfg.ShowTimestamp, "ShowTimestamp")
				isTrue(t, cfg.FollowSymlinks, "FollowSymlinks")
			},
		},
		{
			name:      "cleanup scope and prefix",
			overrides: []string{"cleanup_scope=prefix", "cleanup_prefix=run-"},
			verify: func(t *testing.T, cfg *Config) {
				equal(t, cfg.CleanupScope, "prefix", "CleanupScope")
				equal(t, cfg.CleanupPrefix, "run-", "CleanupPrefix")
			},
		},
		{
			name:      "octal file mode",
			overrides: []string{"file_mode=0o640"},
			verify:    func(t *testing.T, cfg *Config) { equal(t, cfg.FileMode, int64(0o640), "FileMode") },
		},
		{
			name:      "float and policy values",
			overrides: []string{"retention_period_hrs=1.5", "sanitization=txt"},
			verify: func(t *testing.T, cfg *Config) {
				equal(t, cfg.RetentionPeriodHrs, 1.5, "RetentionPeriodHrs")
				equal(t, cfg.Sanitization, PolicyTxt, "Sanitization")
			},
		},
		{name: "missing separator", overrides: []string{"invalid"}, wantErr: "expected key=value"},
		{name: "empty key", overrides: []string{"=value"}, wantErr: "key cannot be empty"},
		{name: "unknown key", overrides: []string{"unknown_key=value"}, wantErr: "unknown configuration key"},
		{name: "bad integer", overrides: []string{"buffer_size=not_a_number"}, wantErr: "invalid integer value"},
		{name: "bad boolean", overrides: []string{"enable_file=yes-please"}, wantErr: "invalid boolean value"},
		{name: "decimal file mode", overrides: []string{"file_mode=384"}, wantErr: "invalid octal value"},
		{name: "bad level name", overrides: []string{"level=verbose"}, wantErr: "invalid level string"},
		// Field parse succeeds; rejection happens in Validate
		{name: "unvalidated policy", overrides: []string{"sanitization=bogus"}, wantErr: "invalid sanitization policy"},
		{
			name:      "every malformed override, a line each",
			overrides: []string{"unknown_key=1", "buffer_size=x"},
			wantErr:   "unknown configuration key 'unknown_key'\nlog: invalid integer value for buffer_size",
			wantKeys:  "unknown_key buffer_size",
		},
		{
			name:      "every validation failure",
			overrides: []string{"format=xml", "trace_depth=11"},
			wantErr:   "invalid format: 'xml' (use txt, json, or raw)\nlog: trace_depth must be between 0 and 10",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := *logger.GetConfig()
			err := logger.ApplyConfigString(tt.overrides...)

			if tt.wantErr != "" {
				errContains(t, err, tt.wantErr, "ApplyConfigString")
				if tt.wantKeys != "" {
					equal(t, configErrorKeys(t, err), tt.wantKeys, "keys")
				}
				equal(t, *logger.GetConfig(), before, "config must be unchanged on error")
				return
			}
			mustNoErr(t, err, "ApplyConfigString")
			tt.verify(t, logger.GetConfig())
		})
	}
}

// TestLoggerLoggingLevels checks level-based filtering of emitted records.
func TestLoggerLoggingLevels(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	logger.Debug("debug message")
	logger.Info("info message")
	logger.Warn("warn message")
	logger.Error("error message")
	mustNoErr(t, logger.Flush(time.Second), "Flush")

	// Writes are asynchronous; poll until all expected records land
	mustEventually(t, time.Second, "log records written", func() bool {
		c := readLog(t, tmpDir)
		return strings.Contains(c, "info message") &&
			strings.Contains(c, "warn message") &&
			strings.Contains(c, "error message")
	})

	content := readLog(t, tmpDir)
	notContains(t, content, "debug message", "debug below configured level")
}

// A trace starts at the caller of the logging method, whichever method it is;
// a zero depth adds none
func TestTraceStartsAtCaller(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	cfg := logger.GetConfig()
	cfg.Level = LevelDebug
	cfg.Format = "txt"
	cfg.ShowTimestamp = false
	cfg.ShowLevel = false
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	logger.Info("untraced")
	logger.DebugTrace(1, "debug-trace")
	logger.LogTrace(1, "log-trace") // stamped with the time as well
	logger.LogContext(Context{}, 0, LevelInfo, 1, "log-context")
	mustNoErr(t, logger.Flush(time.Second), "Flush")

	lines := strings.Split(strings.TrimSuffix(readLog(t, tmpDir), "\n"), "\n")
	mustEqual(t, len(lines), 4, "records")
	equal(t, lines[0], "untraced", "zero depth")
	for i, msg := range []string{"debug-trace", "log-trace", "log-context"} {
		isTrue(t, strings.HasSuffix(lines[i+1], " TestTraceStartsAtCaller "+msg) ||
			lines[i+1] == "TestTraceStartsAtCaller "+msg, lines[i+1])
	}
}

// TestLoggerConcurrency exercises concurrent producers against a single processor.
func TestLoggerConcurrency(t *testing.T) {
	logger, _ := newTestLogger(t)

	const goroutines, perGoroutine = 10, 100
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := range perGoroutine {
				logger.Info("goroutine", i, "log", j)
			}
		}(i)
	}
	wg.Wait()
	noErr(t, logger.Flush(time.Second), "Flush")

	// An upper bound: how the records split between processed and dropped
	// depends on how fast the queue drains
	processed := logger.state.TotalLogsProcessed.Load()
	dropped := logger.state.TotalDroppedLogs.Load()
	if total := uint64(goroutines * perGoroutine); processed+dropped > total {
		t.Errorf("counters exceed submitted records: processed=%d dropped=%d total=%d",
			processed, dropped, total)
	}
	if processed == 0 {
		t.Error("no records processed")
	}
}

// TestConsoleWriterTakesEveryTarget verifies each console target, split's warn
// records included, writes to a console writer set before ApplyConfig.
func TestConsoleWriterTakesEveryTarget(t *testing.T) {
	for _, target := range []string{"stdout", "stderr", "split"} {
		t.Run(target, func(t *testing.T) {
			var out bytes.Buffer
			logger := NewLogger()
			logger.SetConsoleWriter(&out)
			cfg := DefaultConfig()
			cfg.EnableConsole = true
			cfg.EnableFile = false
			cfg.ConsoleTarget = target

			mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")
			mustNoErr(t, logger.Start(), "Start")
			logger.Info("console info")
			logger.Error("console error")
			mustNoErr(t, logger.Shutdown(time.Second), "Shutdown")
			contains(t, out.String(), "console info", "info record")
			contains(t, out.String(), "console error", "error record")
		})
	}
}

// TestConsoleWriterNilRestoresTarget verifies nil returns a running logger's
// console output to the configured stdout and stderr.
func TestConsoleWriterNilRestoresTarget(t *testing.T) {
	var out bytes.Buffer
	logger := NewLogger()
	cfg := DefaultConfig()
	cfg.EnableFile = false
	cfg.ConsoleTarget = "split"
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")
	mustNoErr(t, logger.Start(), "Start")
	t.Cleanup(func() { _ = logger.Shutdown() })

	logger.SetConsoleWriter(&out)
	logger.Info("redirected")
	mustNoErr(t, logger.Flush(time.Second), "Flush")
	contains(t, out.String(), "redirected", "record after SetConsoleWriter")

	logger.SetConsoleWriter(nil)
	got := logger.state.StdoutWriter.Load().(*sink)
	equal(t, got.w, io.Writer(os.Stdout), "below warn")
	equal(t, got.warn, io.Writer(os.Stderr), "warn and above")
}

// TestLoggerWrite verifies Write emits raw bytes with no formatting, framing, or sanitization.
func TestLoggerWrite(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	// PolicyTxt would hex-encode control bytes; FlagRaw must bypass it
	cfg := logger.GetConfig()
	cfg.Sanitization = PolicyTxt
	cfg.Format = "txt"
	mustNoErr(t, logger.ApplyConfig(cfg), "ApplyConfig")

	logger.Write("raw", "output", 123)
	logger.Write("\x1b[31m")
	mustNoErr(t, logger.Flush(time.Second), "Flush")

	mustEventually(t, time.Second, "raw record written", func() bool {
		return strings.Contains(readLog(t, tmpDir), "\x1b[31m")
	})

	content := readLog(t, tmpDir)
	contains(t, content, "raw output 123", "space-joined raw args")
	notContains(t, content, "<1b>", "sanitizer must be bypassed under FlagRaw")
	if strings.HasSuffix(content, "\n") {
		t.Error("Write must not append a trailing newline")
	}
}

// WriteLines writes after what was logged before it, rotating like any record,
// and refuses where nothing would write: no file output, or no processor
func TestWriteLinesKeepsItsPlaceAndRefusesWithoutAWriter(t *testing.T) {
	l := NewLogger()
	mustErr(t, l.WriteLines([]byte("x\n")), "before ApplyConfig")
	c := DefaultConfig()
	mustNoErr(t, l.ApplyConfig(c), "ApplyConfig")
	mustNoErr(t, l.Start(), "Start")
	mustErr(t, l.WriteLines([]byte("x\n")), "without file output")
	c.EnableConsole, c.EnableFile, c.Directory, c.MaxSizeKB = false, true, t.TempDir(), 1
	mustNoErr(t, l.ApplyConfig(c), "file output")
	l.Write(strings.Repeat("a", 599) + "\n")
	mustNoErr(t, l.WriteLines([]byte(strings.Repeat("b", 299)+"\n")), "WriteLines")
	mustNoErr(t, l.WriteLines([]byte(strings.Repeat("c", 599)+"\n")), "past the size")
	equal(t, readLog(t, c.Directory), strings.Repeat("c", 599)+"\n", "the file after a rotation")
	equal(t, countLogFiles(t, c.Directory), 2, "files")
	contains(t, readAllLogs(t, c.Directory), "a\nb", "the record, then the lines")
	mustNoErr(t, l.Stop(), "Stop")
	mustErr(t, l.WriteLines([]byte("x\n")), "stopped")
	mustNoErr(t, l.Shutdown(), "Shutdown")
	mustErr(t, l.WriteLines([]byte("x\n")), "shut down")
}
