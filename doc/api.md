# API Reference

## Lifecycle

- `NewLogger() *Logger`: a logger with `DefaultConfig()`, not yet initialized; nothing is emitted until `ApplyConfig` and `Start` succeed
- `ApplyConfig(cfg *Config) error`: validate and apply a copy of `cfg`; see [configuration](configuration.md)
- `ApplyConfigString(overrides ...string) error`: apply `key=value` overrides to the configuration in force; every malformed override is reported together, then every validation failure
- `(*Config).Validate() error`: every failure of a configuration, without touching a file; `ApplyConfig` runs it
- `GetConfig() *Config`: a copy of the configuration in force
- `Start() error`: start the processor; a repeated call is a no-op
- `Stop(timeout ...time.Duration) error`: close emission, drain the accepted records, sync the file and join the processor; `Start` may follow
- `Shutdown(timeout ...time.Duration) error`: `Stop`, then close the file, synced once more if `Stop` failed to; a fresh `ApplyConfig` makes the logger usable again
- `Flush(timeout time.Duration) error`: write the records queued before the call and sync the file; later records do not extend it, so sustained producers cannot starve it

The timeouts of `Stop` and `Shutdown` default to twice `flush_interval_ms` and bound the join after the lifecycle lock is taken. A restart from `ApplyConfig` waits up to 5 s, or twice `flush_interval_ms` if longer; should that time out, `ApplyConfig` fails and the logger stays stopped until `Start`. On a timeout the processor keeps its file and formatter: `Start` and `ApplyConfig` refuse to replace them until it exits, and a retried `Stop` or `Shutdown` waits again. `Flush`'s timeout covers queueing and confirmation; a concurrent stop returns a stopped-processor error.

## Logging

Arguments are kept as positional values, a JSON array in JSON format, except by `LogKV`; see the [logging guide](logging.md) for keyed fields and output. The trace level has no method of its own: log at `LevelTrace` with `LogKV` or `LogContext`. The timestamps, levels and traces below are those of txt and json; the raw format writes the arguments alone.

- `Debug`, `Info`, `Warn`, `Error(args ...any)`: a record at that level, traced `trace_depth` frames
- `DebugTrace`, `InfoTrace`, `WarnTrace`, `ErrorTrace(depth int, args ...any)`: traced `depth` frames, 0 to 10, from the caller
- `Log(args ...any)`: a timestamp but no level
- `LogTrace(depth int, args ...any)`: `Log` with a trace
- `Message(args ...any)`: neither timestamp nor level, in the configured format and sanitization
- `LogStructured(level int64, message string, fields map[string]any)`: in JSON, `"message"` and the marshaled `"fields"` object
- `LogKV(level int64, args ...any)`: alternating keys and values, a JSON object, traced `trace_depth` frames
- `Write(args ...any)`: the arguments space-separated, bypassing format and sanitization, without a newline
- `WriteLines(data []byte) error`: whole lines to the file alone, as they are, in a write of their own after the records queued before the call; it returns once the file has them, or with why it has none: they are then the caller's to write again, and not counted as dropped. A disk found low is looked at anew at each call. They reach the disk at the next sync, as any record
- `LogContext(ctx Context, flags, level, depth int64, args ...any)`: explicit context, flags, level and depth

## Filtering and Context

- `Enabled(level int64) bool`: one atomic load; guard a call site that builds costly arguments
- `SetLevel(level int64)`: change the threshold without a restart
- `Flags() int64`: the default flags from `show_timestamp` and `show_level`, to combine with `FlagKV`
- `SetContextKeys(tag string, vals ...string)`: name the keys of `Context.Tag` and up to `ContextSlots` (3) counters; an empty name is omitted
- `Dropped() uint64`: records lost since the logger was made: refused by a full queue, a stop under way or a restart from `ApplyConfig`, left by a processor that faulted, failed at the output, or deleted with an active file over the total; the PROC heartbeat's `total_dropped_logs`. Records logged while stopped are not counted

## Host Integration

- `SetConsoleWriter(w io.Writer)`: console output goes to `w` for every `console_target`; nil restores stdout and stderr. It holds across `ApplyConfig`
- `SetErrorHandler(fn func(string))`: internal diagnostics go to `fn` instead of stderr, their default; required where stderr writes corrupt a TUI
- `SetSpawn(fn func(func()))`: the launcher `Start` runs the processor with, for hosts that own panic recovery; call it before `Start`; nil restores `go`

## Constants and Helpers

```go
const (
	LevelTrace int64 = -8
	LevelDebug int64 = -4
	LevelInfo  int64 = 0
	LevelWarn  int64 = 4
	LevelError int64 = 8

	// Heartbeat record levels; heartbeats bypass the threshold, these levels do not
	LevelProc int64 = 12
	LevelDisk int64 = 16
	LevelSys  int64 = 20
)
```

- `Level(name string) (int64, error)`: parse `trace`, `debug`, `info`, `warn`, `error`, `proc`, `disk` or `sys`, any case
- `LevelToString(level int64) string`: the display name, `LEVEL(n)` for others
- Flags `FlagRaw`, `FlagShowTimestamp`, `FlagShowLevel`, `FlagStructuredJSON`, `FlagNoTimestamp`, `FlagNoLevel`, `FlagKV`, `FlagDefault`, and policies `PolicyRaw`, `PolicyJSON`, `PolicyTxt`, `PolicyShell`: re-exported from the [formatter and sanitizer](formatting.md) packages
- `Context` and `ContextSlots`: re-exported from the formatter package

## Errors

Errors start with `log: `, once:

```
log: invalid format: 'xml' (use txt, json, or raw)
log: buffer_size must be positive: 0
log: failed to create log directory '/var/log/app': mkdir /var/log/app: permission denied
log: logger not initialized or already shut down
log: timeout waiting for flush confirmation (1s)
```

A refused setting is a `*ConfigError{Key string; Err error}`, `Key` its configuration key. `Validate`, `ApplyConfig`, `ApplyConfigString` and `Build` return every one joined, a line each: `errors.As` finds the first, and the joined error's `Unwrap() []error` lists them all.

## Thread Safety

Logger methods are safe for concurrent use. Lifecycle and configuration changes are serialized; enqueues take no lock, and a stop closes the queue before its last drain, so it cannot strand a record. Do not copy a Logger, Formatter, Sanitizer or Builder after use.

Emission copies the argument slice, and `LogStructured` the top-level fields map. Referenced values (byte slices, nested maps and slices, pointers, Stringers, custom marshalers) stay the caller's: keep them unchanged until a successful `Flush` or `Stop`, or pass a snapshot. Do not change a `Config` while `ApplyConfig` reads it.

Builders and standalone formatter or sanitizer configuration are not synchronized; finish configuring before sharing. `SetSpawn` launchers must start the function asynchronously and return promptly. Error handlers and console writers must return promptly and must not call lifecycle or configuration methods, `Flush` or `WriteLines`.
