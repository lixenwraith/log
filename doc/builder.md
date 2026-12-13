# Builder

`NewBuilder()`, like a zero-value `Builder`, starts from `DefaultConfig()`; each setter returns the builder for chaining, and `Build()` creates the logger and applies the configuration. A builder is not safe for concurrent use; each built logger owns a snapshot of the configuration.

## Setters

Each setter sets the [configuration key](configuration.md) of the same name in snake case: `MaxSizeKB` sets `max_size_kb`. `LevelString` takes a level name for `level`, and the MB setters convert to the KB keys.

- Records: `Level(int64)`, `LevelString(string)`, `Format(string)`, `Sanitization(sanitizer.PolicyPreset)`, `ShowTimestamp(bool)`, `ShowLevel(bool)`, `TimestampFormat(string)`, `TimestampUTC(bool)`, `TraceDepth(int64)`
- Output: `EnableConsole(bool)`, `ConsoleTarget(string)`, `EnableFile(bool)`, `InternalErrorsToStderr(bool)`
- File: `Name(string)`, `Directory(string)`, `Extension(string)`, `CleanupScope(string)`, `CleanupPrefix(string)`, `FollowSymlinks(bool)`, `FileMode(int64)`, `RetentionPeriodHrs(float64)`, `RetentionCheckMins(float64)`
- Sizes, in KB or in MB: `MaxSizeKB`/`MaxSizeMB`, `MaxTotalSizeKB`/`MaxTotalSizeMB`, `MinDiskFreeKB`/`MinDiskFreeMB`, all `int64`
- Timing: `BufferSize(int64)`, `FlushIntervalMs(int64)`, `EnablePeriodicSync(bool)`, `DiskCheckIntervalMs(int64)`, `EnableAdaptiveInterval(bool)`, `MinCheckIntervalMs(int64)`, `MaxCheckIntervalMs(int64)`
- Heartbeats: `HeartbeatLevel(int64)`, `HeartbeatIntervalS(int64)`
- `ContextKeys(tag string, vals ...string)`: the keys `SetContextKeys` names, see the [logging guide](logging.md)

## Build

```go
func (b *Builder) Build() (*Logger, error)
```

`Build` returns every setter error (an unknown level name, an MB size out of range) joined, or every validation failure, or the file error of `ApplyConfig`. The logger it returns is configured but not started.

```go
logger, err := log.NewBuilder().
	Directory("/var/log/app").
	EnableFile(true).
	Format("json").
	LevelString("debug").
	Build()
if err != nil { return err }
defer logger.Shutdown()

if err := logger.Start(); err != nil { return err }
logger.Info("Application started")
```
