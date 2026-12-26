# Disk Management

## Rotation

```go
logger.ApplyConfigString("max_size_kb=100000", "max_total_size_kb=1000000") // rotate at 100 MB, keep 1 GB
```

1. For each record, the logger checks whether it would take the active file past `max_size_kb`. An empty file is never rotated, so a record larger than the limit gets a file of its own.
2. It closes `{name}.{extension}` and renames it to `{name}_{YYMMDD}_{HHMMSS}[_N].{extension}`, the counter avoiding names already taken; a file already removed leaves nothing to archive.
3. It opens a new active file, created with `file_mode` (0600 by default).
4. A rotation that fails is reported once and tried again every 100 ms: a file that could not be renamed is written on under its name, past its size; while none can be opened, records drop and are counted.

For example `myapp.log` becomes `myapp_240115_143022.log`, then `myapp_240115_143022_1.log` on a collision. Periodic sync, `Flush`, `Stop` and `Shutdown` are the sync points; closing a file alone does not guarantee crash durability. Periodic sync follows a write by one flush interval, so an idle logger makes no fsync calls and runs no timer for them.

Records queued together are written in one call, some 32 KiB at a time, and every write ends where a record does. A process killed during one may leave the last line cut; the next to open the file, unless through a symlink, ends that line before its first record. Before code of the host's runs, a console writer, an error handler or the method of a logged value, the records ahead of it are written: code that stalls or ends the process takes none with it. What a failed write leaves, as on a full disk, is tried once more after a disk check, which may make room; records still not whole in the file are dropped and counted, and a line left torn is ended before the next record, unless that is one of `Write`'s, which stays as given. Lines of `WriteLines` that still find no room are cut off the file again, all of them, unless another program wrote behind them, and its caller gets the error.

Every open of the log path keeps only a regular file and, on unix, never blocks on a FIFO. The first open, in `ApplyConfig`, refuses a symlink at the log path unless `follow_symlinks` is on; the reopens after a rotation or an external change always refuse one. With it on, a link to a missing target creates the target, and a rotation renames the symlink itself, which becomes the archive, the new active file being a regular file in the directory.

`follow_symlinks` guards the file's own name, not the way to it: a symlinked directory in the path is followed by every open and by cleanup, and outside unix systems the key has no effect. Nor does the logger check who may write the directory: keep the log in one that only its owner and trusted users can write.

## External Edits

The logger writes with `O_APPEND` to whatever file its path names. It checks the path before a record that comes 100 ms or more after the last check, so ten times a second at most, and at every `Flush`, at `Stop` and before a size rotation.

- Edited in place: `truncate -s 0`, `: > app.log`, nano, `echo note >> app.log`, logrotate `copytruncate`
  - The next record lands at the new end of the file; the tracked size is re-read at each check.
- Replaced, removed or moved: vim (it saves by renaming), `sed -i`, `perl -i`, `rm`, `mv`, logrotate `create`
  - The path is opened again, and created if missing; no signal or reopen call is needed.
  - Records written between the change and that check go to the old file: lost with a removed file, kept in a moved one.
  - On unix a symlink or a non-regular file at the path is refused, reported once as an internal error, and the old handle stays in use until the path is usable.
  - On Windows the open file cannot be renamed or removed while the logger holds it.
  - Disk heartbeats count reopens as `reopened_files`.
- Not preventable by a writer: an editor saves the snapshot it read, overwriting records logged while it had the file open (vim and nano warn first). A note appended without a final newline joins the next record's line.

## Cleanup

Cleanup, retention and the total-size limit manage the regular files of `cleanup_scope`, and nothing else in the directory:

- `own`, the default: `{name}.{extension}` and its archives (a counter of at most five digits), so other loggers and programs can share the directory. A name with a dot and an empty extension is matched as it is written.
- `prefix`: those, and every file that starts with `cleanup_prefix` and carries the extension; with an empty extension the prefix alone selects. It is the scope for per-run names (`app-<time>`), whose earlier runs `own` never sees; two such loggers running at once manage each other's files, the active one included.
- `extension`: every file with the extension, including other programs' files: for a directory this logger owns alone.

Every scope spares the active file under any name, directories and symlinks. A console-only logger deletes nothing.

```go
logger.ApplyConfigString(
	"max_total_size_kb=5000000", // 5 GB of log files
	"min_disk_free_kb=500000",   // keep 500 MB free
)
```

When a limit is not met, the logger deletes the oldest archives until it is, counting each in the disk heartbeat's `deleted_files`. An active file that alone exceeds the total, one record larger than it or a total lowered under the file, is rotated and deleted with the archives: the loss is reported as an internal error and the records written to it count as dropped. While a cleanup cannot meet the limits, records skip the file and count as dropped; the console still gets them. The episode is reported once: as an internal error, and as an ERROR record on the console when it is enabled.

The limits are checked when the processor starts, every `disk_check_interval_ms` (adaptive between `min_check_interval_ms` and `max_check_interval_ms` with `enable_adaptive_interval`), after every 10 MB written and after a failed write; they can be exceeded between checks, and a limit changed on a running logger acts at the next one. Between readings of the directory a check adds up what this logger wrote; the directory is read again once that is a quarter of the room the last reading left, or half of `disk_check_interval_ms` has passed, so several loggers can share a scope, and files are deleted on a fresh reading alone. `min_disk_free_kb` is inert where statfs is unavailable (Windows, wasm, plan9, OpenBSD, NetBSD, Solaris, illumos).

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
