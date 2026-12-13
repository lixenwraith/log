package log

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDefaultConfig verifies default values and copy independence.
func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	equal(t, cfg.Level, LevelInfo, "Level")
	equal(t, cfg.Name, "log", "Name")
	equal(t, cfg.Extension, "log", "Extension")
	equal(t, cfg.Directory, "./log", "Directory")
	equal(t, cfg.Format, "raw", "Format")
	equal(t, cfg.Sanitization, PolicyRaw, "Sanitization")
	equal(t, cfg.ConsoleTarget, "stderr", "ConsoleTarget")
	equal(t, cfg.TimestampFormat, time.RFC3339Nano, "TimestampFormat")
	equal(t, cfg.BufferSize, int64(1024), "BufferSize")
	isTrue(t, cfg.ShowTimestamp, "ShowTimestamp")
	isTrue(t, cfg.ShowLevel, "ShowLevel")
	isTrue(t, cfg.EnableConsole, "EnableConsole")
	isFalse(t, cfg.EnableFile, "EnableFile")
	// The safe side of each: delete own files only, refuse a link, report failures
	equal(t, cfg.CleanupScope, "own", "CleanupScope")
	isFalse(t, cfg.FollowSymlinks, "FollowSymlinks")
	isTrue(t, cfg.InternalErrorsToStderr, "InternalErrorsToStderr")

	noErr(t, cfg.Validate(), "default config must validate")

	// Each call must yield an independent copy of the package-level default
	other := DefaultConfig()
	if cfg == other {
		t.Error("DefaultConfig returned a shared pointer")
	}
	cfg.Level = LevelError
	equal(t, other.Level, LevelInfo, "second copy must be unaffected")
}

// TestConfigClone verifies full-value copy and bidirectional independence.
func TestConfigClone(t *testing.T) {
	src := DefaultConfig()
	src.Level = LevelDebug
	src.Directory = "/custom/path"
	src.RetentionPeriodHrs = 12.5

	dst := src.Clone()
	mustEqual(t, *dst, *src, "clone must equal source")

	src.Level = LevelError
	equal(t, dst.Level, LevelDebug, "clone unaffected by source mutation")

	dst.Name = "renamed"
	equal(t, src.Name, "log", "source unaffected by clone mutation")
}

// TestConfigValidate covers each validation branch.
func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name      string
		modify    func(*Config)
		wantError string
	}{
		{"valid config", func(c *Config) {}, ""},
		{"empty name", func(c *Config) { c.Name = "" }, "log name cannot be empty"},
		{"whitespace name", func(c *Config) { c.Name = "   " }, "log name cannot be empty"},
		{"invalid format", func(c *Config) { c.Format = "invalid" }, "invalid format"},
		{"invalid sanitization", func(c *Config) { c.Sanitization = "bogus" }, "invalid sanitization policy"},
		{"extension with dot", func(c *Config) { c.Extension = ".log" }, "extension should not start with dot"},
		{"empty timestamp format", func(c *Config) { c.TimestampFormat = " " }, "timestamp_format cannot be empty"},
		{"invalid console target", func(c *Config) { c.ConsoleTarget = "invalid" }, "invalid console_target"},
		{"zero buffer size", func(c *Config) { c.BufferSize = 0 }, "buffer_size must be positive"},
		{"negative buffer size", func(c *Config) { c.BufferSize = -1 }, "buffer_size must be positive"},
		{"negative max size", func(c *Config) { c.MaxSizeKB = -1 }, "max_size_kb cannot be negative"},
		{"negative total size", func(c *Config) { c.MaxTotalSizeKB = -1 }, "max_total_size_kb cannot be negative"},
		{"negative min disk free", func(c *Config) { c.MinDiskFreeKB = -1 }, "min_disk_free_kb cannot be negative"},
		{"zero flush interval", func(c *Config) { c.FlushIntervalMs = 0 }, "flush_interval_ms must be positive"},
		{"zero disk check interval", func(c *Config) { c.DiskCheckIntervalMs = 0 }, "disk_check_interval_ms must be positive"},
		{"negative trace depth", func(c *Config) { c.TraceDepth = -1 }, "trace_depth must be between 0 and 10"},
		{"excessive trace depth", func(c *Config) { c.TraceDepth = 11 }, "trace_depth must be between 0 and 10"},
		{"boundary trace depth", func(c *Config) { c.TraceDepth = 10 }, ""},
		{"negative retention", func(c *Config) { c.RetentionPeriodHrs = -1 }, "retention_period_hrs cannot be negative"},
		{"invalid heartbeat level", func(c *Config) { c.HeartbeatLevel = 4 }, "heartbeat_level must be between 0 and 3"},
		{"unknown cleanup scope", func(c *Config) { c.CleanupScope = "all" }, "invalid cleanup_scope"},
		{"extension scope without an extension", func(c *Config) { c.CleanupScope, c.Extension = "extension", "" }, "needs an extension"},
		{"prefix scope without a prefix", func(c *Config) { c.CleanupScope = "prefix" }, "cleanup_prefix cannot be empty"},
		{"prefix with a separator", func(c *Config) { c.CleanupScope, c.CleanupPrefix = "prefix", "../run-" }, "cleanup_prefix must be the start of a filename"},
		{"prefix scope", func(c *Config) { c.CleanupScope, c.CleanupPrefix = "prefix", "run-" }, ""},
		{
			name:      "retention enabled without check interval",
			modify:    func(c *Config) { c.RetentionPeriodHrs = 1; c.RetentionCheckMins = 0 },
			wantError: "retention_check_mins must be positive",
		},
		{
			name:      "heartbeat enabled without interval",
			modify:    func(c *Config) { c.HeartbeatLevel = 1; c.HeartbeatIntervalS = 0 },
			wantError: "heartbeat_interval_s must be positive",
		},
		{
			name:      "min greater than max check interval",
			modify:    func(c *Config) { c.MinCheckIntervalMs = 1000; c.MaxCheckIntervalMs = 500 },
			wantError: "min_check_interval_ms",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.modify(cfg)
			err := cfg.Validate()

			if tt.wantError == "" {
				noErr(t, err, "Validate")
				return
			}
			errContains(t, err, tt.wantError, "Validate")
		})
	}
}

// TestConfigRequiresRestart verifies which field changes force a processor restart.
func TestConfigRequiresRestart(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		want   bool
	}{
		{"no change", func(c *Config) {}, false},
		{"level", func(c *Config) { c.Level = LevelError }, false},
		{"format", func(c *Config) { c.Format = "json" }, false},
		{"sanitization", func(c *Config) { c.Sanitization = PolicyTxt }, false},
		{"trace depth", func(c *Config) { c.TraceDepth = 3 }, false},
		{"console target", func(c *Config) { c.ConsoleTarget = "stdout" }, false},
		{"buffer size", func(c *Config) { c.BufferSize = 2048 }, true},
		{"enable file", func(c *Config) { c.EnableFile = !c.EnableFile }, true},
		{"directory", func(c *Config) { c.Directory = "/other" }, true},
		{"name", func(c *Config) { c.Name = "other" }, true},
		{"extension", func(c *Config) { c.Extension = "txt" }, true},
		{"cleanup scope", func(c *Config) { c.CleanupScope = "extension" }, true},
		{"cleanup prefix", func(c *Config) { c.CleanupPrefix = "run-" }, true},
		{"flush interval", func(c *Config) { c.FlushIntervalMs = 500 }, true},
		{"heartbeat level", func(c *Config) { c.HeartbeatLevel = 2 }, true},
		{"retention period", func(c *Config) { c.RetentionPeriodHrs = 4 }, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldCfg := DefaultConfig()
			newCfg := oldCfg.Clone()
			tt.modify(newCfg)
			equal(t, configRequiresRestart(oldCfg, newCfg), tt.want, "configRequiresRestart")
		})
	}
}

// A total needs a rotation size within it: a file that passes the total alone
// is rotated and deleted whole
func TestSizeLimitsAreCheckedTogether(t *testing.T) {
	for name, tc := range map[string]struct {
		size, total int64
		ok          bool
	}{
		"file above the total":    {100000, 5000, false},
		"no rotation, a total":    {0, 5000, false},
		"file at the total":       {5000, 5000, true},
		"no rotation, no total":   {0, 0, true},
		"a rotation and no total": {100000, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.MaxSizeKB, c.MaxTotalSizeKB = tc.size, tc.total
			if err := c.Validate(); tc.ok {
				noErr(t, err, "Validate")
			} else {
				errContains(t, err, "must be from 1 to max_total_size_kb", "Validate")
			}
		})
	}
}

// file_mode is one of five modes: the owner reads and writes, nobody executes,
// others never write. The refusal shows what was read and how to spell it.
func TestFileModeIsOneOfFive(t *testing.T) {
	for _, mode := range []int64{0o600, 0o640, 0o644, 0o660, 0o664} {
		c := DefaultConfig()
		c.FileMode = mode
		noErr(t, c.Validate(), "valid mode")
	}
	for _, mode := range []int64{0o200, 0o300, 0o400, 0o604, 0o620, 0o666, 0o700, 0o755, 0o1600, 600, -1} {
		c := DefaultConfig()
		c.FileMode = mode
		errContains(t, c.Validate(), "file_mode must be 0600, 0640, 0644, 0660 or 0664", "refused mode")
	}
	c := DefaultConfig()
	c.FileMode = 640 // as a loader reads file_mode = 640
	err := c.Validate()
	errContains(t, err, "got 01200 (decimal 640)", "what was read")
	errContains(t, err, "0o640 in Go and TOML, file_mode=640 in a key=value override", "how to spell it")
}

// A retention check ticks no faster than once a second, and the disk check
// interval lies within the adaptive bounds instead of being clamped to them
func TestIntervalFloors(t *testing.T) {
	for name, tc := range map[string]struct {
		modify    func(*Config)
		wantError string
	}{
		"retention check below a second": {func(c *Config) { c.RetentionCheckMins = 0.01 }, "retention_check_mins must be at least one second"},
		"retention check of a second":    {func(c *Config) { c.RetentionCheckMins = 1.0 / 60 }, ""},
		"disk check below the minimum":   {func(c *Config) { c.DiskCheckIntervalMs = 50 }, "disk_check_interval_ms (50) must be within"},
		"disk check above the maximum":   {func(c *Config) { c.DiskCheckIntervalMs = 60001 }, "disk_check_interval_ms (60001) must be within"},
		"disk check at a bound":          {func(c *Config) { c.DiskCheckIntervalMs = 100 }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			tc.modify(c)
			if err := c.Validate(); tc.wantError == "" {
				noErr(t, err, "Validate")
			} else {
				errContains(t, err, tc.wantError, "Validate")
			}
		})
	}
}

// Validate returns every failure, each a *ConfigError carrying its key; a
// single failure reads as its own text
func TestValidateReturnsEveryFailure(t *testing.T) {
	c := DefaultConfig()
	c.Name, c.Format, c.BufferSize, c.MaxTotalSizeKB = "a/b", "xml", -1, -5
	err := c.Validate()
	equal(t, configErrorKeys(t, err), "name format buffer_size max_total_size_kb", "keys")
	equal(t, strings.Count(err.Error(), "\n"), 3, "one line a failure")

	c = DefaultConfig()
	c.Format = "xml"
	err = c.Validate()
	equal(t, err.Error(), "log: invalid format: 'xml' (use txt, json, or raw)", "single failure")
	var ce *ConfigError
	isTrue(t, errors.As(err, &ce) && ce.Key == "format", "key of a single failure")
}

// TestConcurrentApplyConfig verifies reconfiguration under concurrent load.
func TestConcurrentApplyConfig(t *testing.T) {
	logger, tmpDir := newTestLogger(t)

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cfg := logger.GetConfig()
			if id%2 == 0 {
				cfg.Level, cfg.Format = LevelDebug, "json"
			} else {
				cfg.Level, cfg.Format = LevelInfo, "txt"
			}
			cfg.TraceDepth = int64(id % 5)

			// Non-fatal only: Fatal from a non-test goroutine is undefined behavior
			noErr(t, logger.ApplyConfig(cfg), "concurrent ApplyConfig")
			logger.Info("config test", id)
		}(i)
	}
	wg.Wait()

	logger.Info("after concurrent config")
	noErr(t, logger.Flush(time.Second), "Flush")

	mustEventually(t, time.Second, "post-reconfiguration record written", func() bool {
		return strings.Contains(readLog(t, tmpDir), "after concurrent config")
	})
}
