# Configuration Guide

`NewLogger` starts from `DefaultConfig()`. Apply a whole `Config` with `ApplyConfig`, or `key=value` overrides of the current one with `ApplyConfigString`; the [builder](builder.md) is a third way.

```go
logger := log.NewLogger()
cfg := log.DefaultConfig()
cfg.Level = log.LevelDebug
cfg.Name = "myapp"
cfg.Directory = "/var/log/myapp"
cfg.EnableFile = true
cfg.Format = "json"
if err := logger.ApplyConfig(cfg); err != nil { return err }
if err := logger.Start(); err != nil { return err }
defer logger.Shutdown()

// Overrides of the configuration in force
if err := logger.ApplyConfigString("extension=txt", "format=txt"); err != nil {
	return err
}
```

`ApplyConfig` copies the configuration; the caller may change it afterwards. A failed validation, directory creation or file open leaves the configuration in force unchanged. With `enable_file`, `directory` is made absolute each time a configuration is applied, and `GetConfig` returns that path: a later change of the working directory moves nothing, unless a `Config` still holding a relative path is applied again, so start later changes from `GetConfig` or `ApplyConfigString`. Where the absolute path cannot be walked (a directory above the working directory closed to the user), `directory` stays as given and follows the working directory.

On a started logger, a change to a key marked *restart* below drains the accepted records with the old configuration and file, waiting up to 5 s, then starts the processor again; a record emitted meanwhile is counted as dropped. The other keys apply at once and keep the disk state: changed limits act at the next disk check.

`Validate` touches no file and returns every failure, a line each; each is a `*ConfigError` whose `Key` is a key below. Beside the rules given with the keys: names and extensions are filename components, without path separators or NUL, and an extension has no leading dot; the queue holds 1 to 1,048,576 records; numeric settings are checked for byte-count and duration overflow, and a positive fractional retention setting must be at least one nanosecond. Sizes are decimal: 1 KB = 1,000 bytes, 1 MB = 1,000 KB.

## Keys

Each entry is `key` (type, default).

- Output
  - `enable_console` (bool, `true`): write records to the console
  - `console_target` (string, `"stderr"`): `stdout`, `stderr`, or `split`, which sends WARN and above to stderr and the rest to stdout
  - `enable_file` (bool, `false`, restart): write records to `{directory}/{name}.{extension}`
  - `internal_errors_to_stderr` (bool, `true`): write the logger's own diagnostics to stderr; a `SetErrorHandler` handler takes them instead
- Records
  - `level` (int64, `0`): lowest level emitted; -8 trace, -4 debug, 0 info, 4 warn, 8 error, and the heartbeat levels 12 proc, 16 disk, 20 sys. `ApplyConfigString` and the builder's `LevelString` take the names too
  - `format` (string, `"raw"`): `txt`, `json`, or `raw`; raw writes the arguments alone, and one newline unless they end in one
  - `sanitization` (string, `"raw"`): content policy `raw`, `txt`, `json`, or `shell`, see [formatting](formatting.md)
  - `show_timestamp`, `show_level` (bool, `true`): default display of the timestamp and level
  - `timestamp_format` (string, `time.RFC3339Nano`): Go time layout
  - `timestamp_utc` (bool, `false`): write the timestamp in UTC rather than the host's zone
  - `trace_depth` (int64, `0`): call frames traced by the plain logging methods, 0 to 10
- File
  - `name` (string, `"log"`), `extension` (string, `"log"`), `directory` (string, `"./log"`): restart
  - `max_size_kb` (int64, `1000`): rotate before a record would take the file past this size; 0 never rotates
  - `max_total_size_kb` (int64, `5000`): size limit of the files of the cleanup scope; 0 disables. A total needs `max_size_kb` from 1 to the total: a file that passes the total alone is deleted whole
  - `min_disk_free_kb` (int64, `10000`): free space to keep on the volume; 0 disables. Inert where statfs is unavailable: Windows, wasm, plan9, OpenBSD, NetBSD, Solaris and illumos
  - `cleanup_scope` (string, `"own"`, restart): the files cleanup, retention and `max_total_size_kb` manage
    - `own`: `{name}.{extension}` and its archives, so the directory can be shared
    - `prefix`: those, and every file that starts with `cleanup_prefix` and carries the extension, as earlier runs under per-run names do
    - `extension`: every file with the extension, for a directory the logger owns alone; refused with an empty extension
  - `cleanup_prefix` (string, `""`, restart): the prefix of the `prefix` scope, without path separators; required by it
  - `follow_symlinks` (bool, `false`): on, the first open follows a symlink at the log path; off, it refuses one on unix, as the reopens always do. [Storage](storage.md) says what it does not guard
  - `file_mode` (int64, `0600`): permissions of the log files the logger creates, one of 0600, 0640, 0644, 0660 and 0664. It is octal: `0o640` in Go and in TOML, `file_mode=640` in an override. The directories it creates add search wherever read is granted, 0600 making 0700 and 0640 making 0750; the umask still applies, and existing files and directories keep their permissions
  - `retention_period_hrs` (float64, `0`, restart): delete archives older than this; 0 disables
  - `retention_check_mins` (float64, `60`, restart): retention check interval, at least one second, and positive while retention is on
- Timing
  - `buffer_size` (int64, `1024`, restart): queue capacity in records; a place takes 8 to 16 bytes while empty, a few hundred while a record waits there
  - `flush_interval_ms` (int64, `100`, restart): sync interval; Stop's default timeout is twice this
  - `enable_periodic_sync` (bool, `true`): sync the file a flush interval after a write that no sync has followed
  - `disk_check_interval_ms` (int64, `5000`, restart): base interval of the disk limit checks, within the two bounds below
  - `enable_adaptive_interval` (bool, `true`, restart): lengthen the disk check interval under a low record rate, shorten it under a high one
  - `min_check_interval_ms` (int64, `100`), `max_check_interval_ms` (int64, `60000`): restart; the bounds of the adaptive interval
- Heartbeats, see [heartbeat](heartbeat.md)
  - `heartbeat_level` (int64, `0`, restart): 0 off, 1 process, 2 adds disk, 3 adds runtime
  - `heartbeat_interval_s` (int64, `60`, restart): positive while heartbeats are on

Configuration keys and `Config` fields correspond through the fields' `toml` tags. A loader that fills the fields from a file reads `level` as a number and `file_mode` as an integer, octal only when written `0o640`.
