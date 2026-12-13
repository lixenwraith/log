# Heartbeat Monitoring

Heartbeats are records of the logger's own statistics, emitted at start and every `heartbeat_interval_s`. They bypass the level threshold, not the queue: a full queue or a failed write drops them like any record, and counts them.

```go
logger.ApplyConfigString(
	"heartbeat_level=2",        // 1 PROC, 2 adds DISK, 3 adds SYS
	"heartbeat_interval_s=300",
)
```

Both keys restart the processor. A sensible start is level 1 or 2 every 300 to 600 s in production, level 3 every 30 to 60 s while investigating.

## Records

Heartbeat fields are keyed (`FlagKV`); txt and json always show their timestamp and level. Sizes are in decimal MB, as the configuration's KB are; fractional values are strings with two decimals.

```
2026-11-29T04:11:16.946660934Z PROC type=proc sequence=1 uptime_hours=0.00 processed_logs=0 total_dropped_logs=0
2026-11-29T04:11:16.946700143Z DISK type=disk sequence=1 rotated_files=0 deleted_files=0 reopened_files=0 total_log_size_mb=0.00 log_file_count=1 current_file_size_mb=0.00 disk_status_ok=true disk_free_mb=60642.25
2026-11-29T04:11:16.947024794Z SYS type=sys sequence=1 alloc_mb=0.36 sys_mb=12.28 num_gc=0 num_goroutine=3
```

```json
{"time":"2026-11-29T04:20:08.375625623Z","level":"PROC","fields":{"type":"proc","sequence":1,"uptime_hours":"0.00","processed_logs":0,"total_dropped_logs":0}}
```

- PROC, level 1
  - `sequence`: heartbeat count, shared by the DISK and SYS records of the same beat
  - `uptime_hours`: since the logger was made
  - `processed_logs`: application records written, heartbeats excluded
  - `total_dropped_logs`: records lost to a full queue, a stop or restart under way or an output failure, or deleted with an active file over the total, heartbeats included; `Dropped()` reads it too
  - `dropped_since_last`: drops since the previous PROC attempt, present when nonzero
- DISK, level 2
  - `rotated_files`, `deleted_files`, `reopened_files`: rotations, cleanup and retention deletions, and paths reopened after an external rename or removal
  - `total_log_size_mb`, `log_file_count`: the files cleanup selects, the active one included; -1 when the directory cannot be read
  - `current_file_size_mb`: the active file
  - `disk_status_ok`: false while the size or free-space limits are not met
  - `disk_free_mb`: free space on the volume, absent where it cannot be read
- SYS, level 3
  - `alloc_mb`, `sys_mb`: heap allocated and memory obtained from the OS
  - `num_gc`, `num_goroutine`: completed GC cycles and live goroutines

PROC counters span the Logger instance, across stop and start.
