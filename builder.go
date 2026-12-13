package log

import (
	"errors"
	"math"
	"slices"

	"github.com/lixenwraith/log/sanitizer"
)

// Builder provides a fluent API for building logger configurations
type Builder struct {
	errs    []error // every setter's error, reported by Build
	cfg     *Config
	ctxTag  string
	ctxVals []string
}

// NewBuilder creates a new configuration builder with default values
func NewBuilder() *Builder {
	return &Builder{}
}

// config makes the defaults on first use, so a zero-value Builder works too
func (b *Builder) config() *Config {
	if b.cfg == nil {
		b.cfg = DefaultConfig()
	}
	return b.cfg
}

// ContextKeys names the record keys for Context values
func (b *Builder) ContextKeys(tag string, vals ...string) *Builder {
	b.ctxTag = tag
	b.ctxVals = slices.Clone(vals)
	return b
}

// Build creates a new Logger instance with the specified configuration
func (b *Builder) Build() (*Logger, error) {
	if len(b.errs) > 0 {
		return nil, errors.Join(b.errs...)
	}

	logger := NewLogger()
	if err := logger.ApplyConfig(b.config()); err != nil {
		return nil, err
	}
	if b.ctxTag != "" || len(b.ctxVals) > 0 {
		logger.SetContextKeys(b.ctxTag, b.ctxVals...)
	}

	return logger, nil
}

func (b *Builder) Level(level int64) *Builder {
	b.config().Level = level
	return b
}

func (b *Builder) LevelString(level string) *Builder {
	levelVal, err := Level(level)
	if err != nil {
		b.errs = append(b.errs, &ConfigError{Key: "level", Err: err})
		return b
	}
	b.config().Level = levelVal
	return b
}

func (b *Builder) Name(name string) *Builder {
	b.config().Name = name
	return b
}

func (b *Builder) Directory(dir string) *Builder {
	b.config().Directory = dir
	return b
}

func (b *Builder) Format(format string) *Builder {
	b.config().Format = format
	return b
}

func (b *Builder) Sanitization(policy sanitizer.PolicyPreset) *Builder {
	b.config().Sanitization = policy
	return b
}

// Extension sets the filename extension without a leading dot
func (b *Builder) Extension(ext string) *Builder {
	b.config().Extension = ext
	return b
}

func (b *Builder) BufferSize(size int64) *Builder {
	b.config().BufferSize = size
	return b
}

func (b *Builder) MaxSizeKB(size int64) *Builder {
	b.config().MaxSizeKB = size
	return b
}

func (b *Builder) MaxSizeMB(size int64) *Builder {
	if size < 0 || size > math.MaxInt64/bytesPerMB {
		b.errs = append(b.errs, &ConfigError{Key: "max_size_kb", Err: fmtErrorf("size in MB is out of range: %d", size)})
		return b
	}
	b.config().MaxSizeKB = size * sizeMultiplier
	return b
}

func (b *Builder) EnableFile(enable bool) *Builder {
	b.config().EnableFile = enable
	return b
}

func (b *Builder) HeartbeatLevel(level int64) *Builder {
	b.config().HeartbeatLevel = level
	return b
}

func (b *Builder) HeartbeatIntervalS(interval int64) *Builder {
	b.config().HeartbeatIntervalS = interval
	return b
}

func (b *Builder) ShowTimestamp(show bool) *Builder {
	b.config().ShowTimestamp = show
	return b
}

func (b *Builder) ShowLevel(show bool) *Builder {
	b.config().ShowLevel = show
	return b
}

func (b *Builder) TimestampFormat(format string) *Builder {
	b.config().TimestampFormat = format
	return b
}

func (b *Builder) TimestampUTC(utc bool) *Builder {
	b.config().TimestampUTC = utc
	return b
}

func (b *Builder) MaxTotalSizeKB(size int64) *Builder {
	b.config().MaxTotalSizeKB = size
	return b
}

func (b *Builder) MaxTotalSizeMB(size int64) *Builder {
	if size < 0 || size > math.MaxInt64/bytesPerMB {
		b.errs = append(b.errs, &ConfigError{Key: "max_total_size_kb", Err: fmtErrorf("size in MB is out of range: %d", size)})
		return b
	}
	b.config().MaxTotalSizeKB = size * sizeMultiplier
	return b
}

func (b *Builder) MinDiskFreeKB(size int64) *Builder {
	b.config().MinDiskFreeKB = size
	return b
}

func (b *Builder) MinDiskFreeMB(size int64) *Builder {
	if size < 0 || size > math.MaxInt64/bytesPerMB {
		b.errs = append(b.errs, &ConfigError{Key: "min_disk_free_kb", Err: fmtErrorf("size in MB is out of range: %d", size)})
		return b
	}
	b.config().MinDiskFreeKB = size * sizeMultiplier
	return b
}

// CleanupScope sets which files cleanup, retention and the size limits manage:
// "own", "prefix" or "extension"
func (b *Builder) CleanupScope(scope string) *Builder {
	b.config().CleanupScope = scope
	return b
}

// CleanupPrefix sets the filename prefix the "prefix" cleanup scope adds
func (b *Builder) CleanupPrefix(prefix string) *Builder {
	b.config().CleanupPrefix = prefix
	return b
}

// FileMode sets the octal permissions of the log files the logger creates
func (b *Builder) FileMode(mode int64) *Builder {
	b.config().FileMode = mode
	return b
}

// FollowSymlinks sets whether the first open follows a symlink at the log path
func (b *Builder) FollowSymlinks(follow bool) *Builder {
	b.config().FollowSymlinks = follow
	return b
}

func (b *Builder) FlushIntervalMs(interval int64) *Builder {
	b.config().FlushIntervalMs = interval
	return b
}

func (b *Builder) TraceDepth(depth int64) *Builder {
	b.config().TraceDepth = depth
	return b
}

func (b *Builder) RetentionPeriodHrs(hours float64) *Builder {
	b.config().RetentionPeriodHrs = hours
	return b
}

func (b *Builder) RetentionCheckMins(mins float64) *Builder {
	b.config().RetentionCheckMins = mins
	return b
}

func (b *Builder) DiskCheckIntervalMs(interval int64) *Builder {
	b.config().DiskCheckIntervalMs = interval
	return b
}

func (b *Builder) EnableAdaptiveInterval(enable bool) *Builder {
	b.config().EnableAdaptiveInterval = enable
	return b
}

func (b *Builder) EnablePeriodicSync(enable bool) *Builder {
	b.config().EnablePeriodicSync = enable
	return b
}

func (b *Builder) MinCheckIntervalMs(interval int64) *Builder {
	b.config().MinCheckIntervalMs = interval
	return b
}

func (b *Builder) MaxCheckIntervalMs(interval int64) *Builder {
	b.config().MaxCheckIntervalMs = interval
	return b
}

// ConsoleTarget sets the console output target ("stdout", "stderr", or "split")
func (b *Builder) ConsoleTarget(target string) *Builder {
	b.config().ConsoleTarget = target
	return b
}

func (b *Builder) InternalErrorsToStderr(enable bool) *Builder {
	b.config().InternalErrorsToStderr = enable
	return b
}

func (b *Builder) EnableConsole(enable bool) *Builder {
	b.config().EnableConsole = enable
	return b
}
