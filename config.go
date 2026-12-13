package log

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/lixenwraith/log/sanitizer"
)

// Config holds all logger configuration values
type Config struct {
	// File and Console output settings
	EnableConsole bool   `toml:"enable_console"` // Enable console output (stdout/stderr)
	ConsoleTarget string `toml:"console_target"` // "stdout", "stderr", or "split"
	EnableFile    bool   `toml:"enable_file"`    // Enable file output

	// Basic settings
	Level     int64  `toml:"level"`     // Log records at or above this Level will be logged
	Name      string `toml:"name"`      // Base name for log files
	Directory string `toml:"directory"` // Directory for log files; applied with file output, made absolute
	Extension string `toml:"extension"` // Log file extension

	// Formatting
	Format          string                 `toml:"format"`           // "txt", "raw", or "json"
	ShowTimestamp   bool                   `toml:"show_timestamp"`   // Add timestamp to log records
	ShowLevel       bool                   `toml:"show_level"`       // Add level to log record
	TimestampFormat string                 `toml:"timestamp_format"` // Time format for log timestamps
	TimestampUTC    bool                   `toml:"timestamp_utc"`    // Write timestamps in UTC
	Sanitization    sanitizer.PolicyPreset `toml:"sanitization"`     // "raw", "json", "txt", "shell"

	// Buffer and size limits
	BufferSize     int64 `toml:"buffer_size"`       // Channel buffer size
	MaxSizeKB      int64 `toml:"max_size_kb"`       // Max size per log file
	MaxTotalSizeKB int64 `toml:"max_total_size_kb"` // Max total size of all logs in dir
	MinDiskFreeKB  int64 `toml:"min_disk_free_kb"`  // Minimum free disk space required

	// Which files cleanup, retention and the size limits manage: "own", "prefix"
	// (those and the names starting with CleanupPrefix), or "extension"
	CleanupScope  string `toml:"cleanup_scope"`
	CleanupPrefix string `toml:"cleanup_prefix"`
	// The first open follows a symlink at the log path; reopens never do
	FollowSymlinks bool `toml:"follow_symlinks"`
	// Octal permissions of created log files; created directories add x to each r
	FileMode int64 `toml:"file_mode"`

	// Timers
	FlushIntervalMs    int64   `toml:"flush_interval_ms"`    // Interval for flushing file buffer
	TraceDepth         int64   `toml:"trace_depth"`          // Default trace depth (0-10)
	RetentionPeriodHrs float64 `toml:"retention_period_hrs"` // Hours to keep logs (0=disabled)
	RetentionCheckMins float64 `toml:"retention_check_mins"` // How often to check retention

	// Disk check settings
	DiskCheckIntervalMs    int64 `toml:"disk_check_interval_ms"`   // Base interval for disk checks
	EnableAdaptiveInterval bool  `toml:"enable_adaptive_interval"` // Adjust interval based on log rate
	EnablePeriodicSync     bool  `toml:"enable_periodic_sync"`     // Periodic sync with disk
	MinCheckIntervalMs     int64 `toml:"min_check_interval_ms"`    // Minimum adaptive interval
	MaxCheckIntervalMs     int64 `toml:"max_check_interval_ms"`    // Maximum adaptive interval

	// Heartbeat configuration
	HeartbeatLevel     int64 `toml:"heartbeat_level"`      // 0=disabled, 1=proc only, 2=proc+disk, 3=proc+disk+sys
	HeartbeatIntervalS int64 `toml:"heartbeat_interval_s"` // Interval seconds for heartbeat

	// Internal error handling
	InternalErrorsToStderr bool `toml:"internal_errors_to_stderr"` // Write internal errors to stderr
}

// defaultConfig is the single source for all configurable default values
var defaultConfig = Config{
	// Output settings
	EnableConsole: true,
	ConsoleTarget: "stderr",
	EnableFile:    false,

	// File settings
	Level:     LevelInfo,
	Name:      "log",
	Directory: "./log",
	Extension: "log",

	// Formatting
	Format:          "raw",
	ShowTimestamp:   true,
	ShowLevel:       true,
	TimestampFormat: time.RFC3339Nano,
	TimestampUTC:    false,
	Sanitization:    PolicyRaw,

	// Buffer and size limits
	BufferSize:     1024,
	MaxSizeKB:      1000,
	MaxTotalSizeKB: 5000,
	MinDiskFreeKB:  10000,

	CleanupScope:   "own",
	FollowSymlinks: false,
	FileMode:       0o600,

	// Timers
	FlushIntervalMs:    100,
	TraceDepth:         0,
	RetentionPeriodHrs: 0.0,
	RetentionCheckMins: 60.0,

	// Disk check settings
	DiskCheckIntervalMs:    5000,
	EnableAdaptiveInterval: true,
	EnablePeriodicSync:     true,
	MinCheckIntervalMs:     100,
	MaxCheckIntervalMs:     60000,

	// Heartbeat settings
	HeartbeatLevel:     0,
	HeartbeatIntervalS: 60,

	// Internal error handling
	InternalErrorsToStderr: true,
}

// DefaultConfig returns a copy of the default configuration
func DefaultConfig() *Config {
	// Create a copy to prevent modifications to the original
	return defaultConfig.Clone()
}

// Clone creates a deep copy of the configuration
func (c *Config) Clone() *Config {
	copiedConfig := *c
	return &copiedConfig
}

// ConfigError is one refused setting: Key is its toml tag, Err what is wrong
// with it. Validate joins one for every failure.
type ConfigError struct {
	Key string
	Err error
}

func (e *ConfigError) Error() string { return e.Err.Error() }
func (e *ConfigError) Unwrap() error { return e.Err }

// Validate checks the configuration without touching the filesystem and
// returns every failure joined, each a *ConfigError
func (c *Config) Validate() error {
	if c == nil {
		return fmtErrorf("configuration cannot be nil")
	}
	var errs []error
	fail := func(key, format string, args ...any) {
		errs = append(errs, &ConfigError{Key: key, Err: fmtErrorf(format, args...)})
	}

	const pathChars = "/\\\x00"
	switch {
	case strings.TrimSpace(c.Name) == "":
		fail("name", "log name cannot be empty")
	case c.Name == "." || c.Name == ".." || strings.ContainsAny(c.Name, pathChars):
		fail("name", "name must be a filename component, without path separators or NUL")
	}
	switch {
	case strings.ContainsAny(c.Extension, pathChars):
		fail("extension", "extension must be a filename component, without path separators or NUL")
	case strings.HasPrefix(c.Extension, "."):
		fail("extension", "extension should not start with dot: %s", c.Extension)
	}
	if c.EnableFile && strings.TrimSpace(c.Directory) == "" {
		fail("directory", "directory cannot be empty when file output is enabled")
	}

	if c.Format != "txt" && c.Format != "json" && c.Format != "raw" {
		fail("format", "invalid format: '%s' (use txt, json, or raw)", c.Format)
	}
	switch c.Sanitization {
	case PolicyRaw, PolicyJSON, PolicyTxt, PolicyShell:
	default:
		fail("sanitization", "invalid sanitization policy: '%s' (use raw, json, txt, or shell)", c.Sanitization)
	}
	if strings.TrimSpace(c.TimestampFormat) == "" {
		fail("timestamp_format", "timestamp_format cannot be empty")
	}
	if c.ConsoleTarget != "stdout" && c.ConsoleTarget != "stderr" && c.ConsoleTarget != "split" {
		fail("console_target", "invalid console_target: '%s' (use stdout, stderr, or split)", c.ConsoleTarget)
	}
	if c.TraceDepth < 0 || c.TraceDepth > 10 {
		fail("trace_depth", "trace_depth must be between 0 and 10: %d", c.TraceDepth)
	}

	// The owner reads and writes, nobody executes, others never write. The
	// decimal is shown too: 640 read as decimal is 01200, which nobody wrote.
	switch c.FileMode {
	case 0o600, 0o640, 0o644, 0o660, 0o664:
	default:
		fail("file_mode", "file_mode must be 0600, 0640, 0644, 0660 or 0664, got %#o (decimal %d): "+
			"it is octal, 0o640 in Go and TOML, file_mode=640 in a key=value override", c.FileMode, c.FileMode)
	}

	if _, ok := cleanupScopes[c.CleanupScope]; !ok {
		fail("cleanup_scope", "invalid cleanup_scope: '%s' (use own, prefix, or extension)", c.CleanupScope)
	} else if c.CleanupScope == "extension" && c.Extension == "" {
		fail("cleanup_scope", "cleanup_scope extension needs an extension: without one it takes every file in the directory")
	}
	switch {
	case strings.ContainsAny(c.CleanupPrefix, pathChars):
		fail("cleanup_prefix", "cleanup_prefix must be the start of a filename, without path separators or NUL")
	case c.CleanupScope == "prefix" && strings.TrimSpace(c.CleanupPrefix) == "":
		fail("cleanup_prefix", "cleanup_prefix cannot be empty with cleanup_scope prefix")
	}

	// One million records already reserve over 100 MiB before make(chan)
	if c.BufferSize <= 0 {
		fail("buffer_size", "buffer_size must be positive: %d", c.BufferSize)
	} else if c.BufferSize > 1<<20 {
		fail("buffer_size", "buffer_size cannot exceed 1048576 records")
	}

	size := func(key string, kb int64) bool {
		switch {
		case kb < 0:
			fail(key, "%s cannot be negative: %d", key, kb)
		case kb > math.MaxInt64/sizeMultiplier:
			fail(key, "%s overflows a byte count: %d", key, kb)
		default:
			return true
		}
		return false
	}
	okSize, okTotal := size("max_size_kb", c.MaxSizeKB), size("max_total_size_kb", c.MaxTotalSizeKB)
	size("min_disk_free_kb", c.MinDiskFreeKB)
	// A file that passes the total alone is rotated and deleted whole
	if okSize && okTotal && c.MaxTotalSizeKB > 0 && (c.MaxSizeKB == 0 || c.MaxSizeKB > c.MaxTotalSizeKB) {
		fail("max_size_kb", "max_size_kb (%d) must be from 1 to max_total_size_kb (%d), or the total 0",
			c.MaxSizeKB, c.MaxTotalSizeKB)
	}

	interval := func(key string, ms int64) bool {
		switch {
		case ms <= 0:
			fail(key, "%s must be positive: %d", key, ms)
		case ms > math.MaxInt64/int64(time.Millisecond):
			fail(key, "%s overflows time.Duration: %d", key, ms)
		default:
			return true
		}
		return false
	}
	if interval("flush_interval_ms", c.FlushIntervalMs) && c.FlushIntervalMs > math.MaxInt64/(2*int64(time.Millisecond)) {
		fail("flush_interval_ms", "flush interval overflows default stop timeout")
	}
	okDisk := interval("disk_check_interval_ms", c.DiskCheckIntervalMs)
	okMin := interval("min_check_interval_ms", c.MinCheckIntervalMs)
	okMax := interval("max_check_interval_ms", c.MaxCheckIntervalMs)
	switch {
	case !okMin || !okMax:
	case c.MinCheckIntervalMs > c.MaxCheckIntervalMs:
		fail("min_check_interval_ms", "min_check_interval_ms (%d) cannot be greater than max_check_interval_ms (%d)",
			c.MinCheckIntervalMs, c.MaxCheckIntervalMs)
	case okDisk && (c.DiskCheckIntervalMs < c.MinCheckIntervalMs || c.DiskCheckIntervalMs > c.MaxCheckIntervalMs):
		fail("disk_check_interval_ms", "disk_check_interval_ms (%d) must be within min_check_interval_ms (%d) and max_check_interval_ms (%d)",
			c.DiskCheckIntervalMs, c.MinCheckIntervalMs, c.MaxCheckIntervalMs)
	}

	retention := func(key string, value, unit float64) bool {
		ns := value * unit
		switch {
		case math.IsNaN(ns) || math.IsInf(ns, 0) || ns >= float64(math.MaxInt64) || value > 0 && ns < 1:
			fail(key, "%s must be finite and representable as time.Duration: %v", key, value)
		case value < 0:
			fail(key, "%s cannot be negative: %v", key, value)
		default:
			return true
		}
		return false
	}
	okPeriod := retention("retention_period_hrs", c.RetentionPeriodHrs, float64(time.Hour))
	okCheck := retention("retention_check_mins", c.RetentionCheckMins, float64(time.Minute))
	switch {
	case !okCheck:
	// Rounded, so that 1.0/60 is a second; a shorter tick only burns CPU
	case c.RetentionCheckMins > 0 && math.Round(c.RetentionCheckMins*float64(time.Minute)) < float64(time.Second):
		fail("retention_check_mins", "retention_check_mins must be at least one second: %v", c.RetentionCheckMins)
	case okPeriod && c.RetentionPeriodHrs > 0 && c.RetentionCheckMins <= 0:
		fail("retention_check_mins", "retention_check_mins must be positive when retention is enabled: %v",
			c.RetentionCheckMins)
	}

	if c.HeartbeatLevel < 0 || c.HeartbeatLevel > 3 {
		fail("heartbeat_level", "heartbeat_level must be between 0 and 3: %d", c.HeartbeatLevel)
	}
	if c.HeartbeatIntervalS > math.MaxInt64/int64(time.Second) {
		fail("heartbeat_interval_s", "heartbeat interval overflows time.Duration")
	} else if c.HeartbeatLevel > 0 && c.HeartbeatIntervalS <= 0 {
		fail("heartbeat_interval_s", "heartbeat_interval_s must be positive when heartbeat is enabled: %d",
			c.HeartbeatIntervalS)
	}

	return errors.Join(errs...)
}

// applyConfigField applies a single key-value override to a Config
// This is the core field mapping logic for string overrides
func applyConfigField(cfg *Config, key, value string) error {
	switch key {
	// Basic settings
	case "level":
		// A number or a level name
		if numVal, err := strconv.ParseInt(value, 10, 64); err == nil {
			cfg.Level = numVal
		} else {
			levelVal, err := Level(value)
			if err != nil {
				return err
			}
			cfg.Level = levelVal
		}
	case "name":
		cfg.Name = value
	case "directory":
		cfg.Directory = value
	case "extension":
		cfg.Extension = value

	// Formatting
	case "format":
		cfg.Format = value
	case "show_timestamp":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for show_timestamp '%s': %w", value, err)
		}
		cfg.ShowTimestamp = boolVal
	case "show_level":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for show_level '%s': %w", value, err)
		}
		cfg.ShowLevel = boolVal
	case "timestamp_format":
		cfg.TimestampFormat = value
	case "timestamp_utc":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for timestamp_utc '%s': %w", value, err)
		}
		cfg.TimestampUTC = boolVal
	case "sanitization":
		cfg.Sanitization = sanitizer.PolicyPreset(value)

	// Buffer and size limits
	case "buffer_size":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for buffer_size '%s': %w", value, err)
		}
		cfg.BufferSize = intVal
	case "max_size_kb":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for max_size_kb '%s': %w", value, err)
		}
		cfg.MaxSizeKB = intVal
	case "max_total_size_kb":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for max_total_size_kb '%s': %w", value, err)
		}
		cfg.MaxTotalSizeKB = intVal
	case "min_disk_free_kb":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for min_disk_free_kb '%s': %w", value, err)
		}
		cfg.MinDiskFreeKB = intVal
	case "cleanup_scope":
		cfg.CleanupScope = value
	case "cleanup_prefix":
		cfg.CleanupPrefix = value
	case "file_mode":
		mode, err := strconv.ParseInt(strings.TrimPrefix(strings.ToLower(value), "0o"), 8, 64)
		if err != nil {
			return fmtErrorf("invalid octal value for file_mode '%s': %w", value, err)
		}
		cfg.FileMode = mode
	case "follow_symlinks":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for follow_symlinks '%s': %w", value, err)
		}
		cfg.FollowSymlinks = boolVal

	// Timers
	case "flush_interval_ms":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for flush_interval_ms '%s': %w", value, err)
		}
		cfg.FlushIntervalMs = intVal
	case "trace_depth":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for trace_depth '%s': %w", value, err)
		}
		cfg.TraceDepth = intVal
	case "retention_period_hrs":
		floatVal, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmtErrorf("invalid float value for retention_period_hrs '%s': %w", value, err)
		}
		cfg.RetentionPeriodHrs = floatVal
	case "retention_check_mins":
		floatVal, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmtErrorf("invalid float value for retention_check_mins '%s': %w", value, err)
		}
		cfg.RetentionCheckMins = floatVal

	// Disk check settings
	case "disk_check_interval_ms":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for disk_check_interval_ms '%s': %w", value, err)
		}
		cfg.DiskCheckIntervalMs = intVal
	case "enable_adaptive_interval":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for enable_adaptive_interval '%s': %w", value, err)
		}
		cfg.EnableAdaptiveInterval = boolVal
	case "enable_periodic_sync":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for enable_periodic_sync '%s': %w", value, err)
		}
		cfg.EnablePeriodicSync = boolVal
	case "min_check_interval_ms":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for min_check_interval_ms '%s': %w", value, err)
		}
		cfg.MinCheckIntervalMs = intVal
	case "max_check_interval_ms":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for max_check_interval_ms '%s': %w", value, err)
		}
		cfg.MaxCheckIntervalMs = intVal

	// Heartbeat configuration
	case "heartbeat_level":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for heartbeat_level '%s': %w", value, err)
		}
		cfg.HeartbeatLevel = intVal
	case "heartbeat_interval_s":
		intVal, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmtErrorf("invalid integer value for heartbeat_interval_s '%s': %w", value, err)
		}
		cfg.HeartbeatIntervalS = intVal

	// Console output settings
	case "enable_console":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for enable_console '%s': %w", value, err)
		}
		cfg.EnableConsole = boolVal
	case "console_target":
		cfg.ConsoleTarget = value
	case "enable_file":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for enable_file '%s': %w", value, err)
		}
		cfg.EnableFile = boolVal

	// Internal error handling
	case "internal_errors_to_stderr":
		boolVal, err := strconv.ParseBool(value)
		if err != nil {
			return fmtErrorf("invalid boolean value for internal_errors_to_stderr '%s': %w", value, err)
		}
		cfg.InternalErrorsToStderr = boolVal

	default:
		return fmtErrorf("unknown configuration key '%s'", key)
	}

	return nil
}

// configRequiresRestart reports whether a change needs a new processor, which
// makes its queue, file and timers as it starts, and finds the oldest file of
// the cleanup scope for retention
func configRequiresRestart(oldCfg, newCfg *Config) bool {
	return oldCfg.BufferSize != newCfg.BufferSize ||
		oldCfg.EnableFile != newCfg.EnableFile ||
		oldCfg.Directory != newCfg.Directory ||
		oldCfg.Name != newCfg.Name ||
		oldCfg.Extension != newCfg.Extension ||
		oldCfg.CleanupScope != newCfg.CleanupScope ||
		oldCfg.CleanupPrefix != newCfg.CleanupPrefix ||
		oldCfg.FlushIntervalMs != newCfg.FlushIntervalMs ||
		oldCfg.DiskCheckIntervalMs != newCfg.DiskCheckIntervalMs ||
		oldCfg.EnableAdaptiveInterval != newCfg.EnableAdaptiveInterval ||
		oldCfg.MinCheckIntervalMs != newCfg.MinCheckIntervalMs ||
		oldCfg.MaxCheckIntervalMs != newCfg.MaxCheckIntervalMs ||
		oldCfg.HeartbeatIntervalS != newCfg.HeartbeatIntervalS ||
		oldCfg.HeartbeatLevel != newCfg.HeartbeatLevel ||
		oldCfg.RetentionCheckMins != newCfg.RetentionCheckMins ||
		oldCfg.RetentionPeriodHrs != newCfg.RetentionPeriodHrs
}
