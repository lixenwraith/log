# Disk Management

## Rotation

```go
logger.ApplyConfigString("max_size_kb=100000") // rotate at 100 MB
```

1. Before each write, the logger checks whether the record would take the active file past `max_size_kb`. An empty file is never rotated, so a record larger than the limit gets a file of its own.
2. It closes `{name}.{extension}` and renames it to `{name}_{YYMMDD}_{HHMMSS}[_N].{extension}`, the counter avoiding names already taken; a file already removed leaves nothing to archive.
3. It opens a new active file, created with `file_mode` (0600 by default).
4. A rotation that fails is reported once and tried again every 100 ms of record time: a file that could not be renamed is written on under its name, past its size; while none can be opened, records drop and are counted.

For example `myapp.log` becomes `myapp_240115_143022.log`, then `myapp_240115_143022_1.log` on a collision. Periodic sync, `Flush`, `Stop` and `Shutdown` are the sync points; closing a file alone does not guarantee crash durability. Periodic sync runs only when the file was written since its last successful sync, so an idle logger makes no fsync calls.

Every open of the log path keeps only a regular file and, on unix, never blocks on a FIFO. The first open, in `ApplyConfig`, follows a symlinked path unless `follow_symlinks` is off; the reopens after a rotation or an external change never do. A rotation therefore renames the symlink itself, which becomes the archive, and the new active file is a regular file in the directory.

## External Edits

The logger writes with `O_APPEND` to whatever file its path names. It checks the path at most once per 10 ms of record time, and at every `Flush`, at `Stop` and before a size rotation.

- Edited in place: `truncate -s 0`, `: > app.log`, nano, `echo note >> app.log`, logrotate `copytruncate`
  - The next record lands at the new end of the file; the tracked size is re-read at each check.
- Replaced, removed or moved: vim (it saves by renaming), `sed -i`, `perl -i`, `rm`, `mv`, logrotate `create`
  - The path is opened again, and created if missing; no signal or reopen call is needed.
  - Records written between the change and that check go to the old file: lost with a removed file, kept in a moved one.
  - On unix a symlink or a non-regular file at the path is refused, reported once as an internal error, and the old handle stays in use until the path is usable.
  - On Windows the open file cannot be renamed or removed while the logger holds it.
  - Disk heartbeats count reopens as `reopened_files`.
- Not preventable by a writer: an editor saves the snapshot it read, overwriting records logged while it had the file open (vim and nano warn first). A note without a final newline joins the next record's line.

## Cleanup

By default, use a directory owned by this logger alone: cleanup, retention and the total-size limit select regular files by extension, including files of earlier runs under other names. With `cleanup_own_files`, they select only `{name}.{extension}` and its archives (a counter of at most five digits), so other loggers and programs can share the directory. Either way they spare the active file under any name, directories and symlinks. With an empty extension, only extensionless files match. A console-only logger deletes nothing.

```go
logger.ApplyConfigString(
	"max_total_size_kb=5000000", // 5 GB of log files
	"min_disk_free_kb=500000",   // keep 500 MB free
)
```

When a limit is not met, the logger deletes the oldest archives until it is, counting each in the disk heartbeat's `deleted_files`. An active file that alone exceeds the total, a record larger than it, is rotated and deleted with the archives. While a cleanup cannot meet the limits, records skip the file and count as dropped; the console still gets them. The episode is reported once: to the error handler, and as an ERROR record on the console when it is enabled.

The limits are checked at start, every `disk_check_interval_ms` (adaptive between `min_check_interval_ms` and `max_check_interval_ms` with `enable_adaptive_interval`), after every 10 MB written and after a failed write; they can be exceeded between checks. `min_disk_free_kb` is inert where statfs is unavailable (Windows, wasm, plan9, OpenBSD, NetBSD, Solaris, illumos).

## Retention

```go
logger.ApplyConfigString(
	"retention_period_hrs=168", // keep 7 days
	"retention_check_mins=60",  // check hourly
)
```

Every `retention_check_mins`, the files cleanup selects that were last modified more than `retention_period_hrs` ago are deleted. The size limits act regardless of age.

## Monitoring

`heartbeat_level=2` adds a DISK record to each [heartbeat](heartbeat.md):

```
2026-11-29T04:11:16.946700143Z DISK type=disk sequence=1 rotated_files=0 deleted_files=0 reopened_files=0 total_log_size_mb=0.00 log_file_count=1 current_file_size_mb=0.00 disk_status_ok=true disk_free_mb=60642.25
```

## Manual Recovery

If cleanup cannot keep up, check the volume (`df -h <log-dir>`), list the archives (`find <log-dir> -maxdepth 1 -type f -name '<name>_*.<ext>'`), and delete the oldest; the logger follows a removed active file.
