# To Do

- `min_disk_free_kb` is inert without statfs. Windows has `GetDiskFreeSpaceExW` through `syscall.NewLazyDLL`, OpenBSD `syscall.Statfs` with `F_bavail` and `F_bsize`; NetBSD, Solaris and illumos need `statvfs`, which `syscall` lacks.
- `level` takes its names, and `file_mode` its octal digits, only through `ApplyConfigString` and the builder: a loader filling `Config` reads integers, `640` as decimal. A level and a mode type with `UnmarshalText` and `MarshalText` closes it once the loader honors them.
- The defaults contradict each other: `format=raw` shows neither the timestamp nor the level that `show_timestamp` and `show_level` default on, and with `sanitization=raw` a default file takes control characters. Default `format=txt`, or the two show keys off.
- A restart from `ApplyConfig` that times out, or a file that fails to open, leaves the directories and the empty file it made. Remove what the call created when it fails.
- The keys are kept in step by hand across the struct tags, the defaults, the string switch, the builder, the restart list and two documents, and no test ties them. One table keyed by tag (parse, restart, validate) drives them; until then a reflection test over the tags.
- Names and extensions refuse only separators and NUL: control characters, surrounding spaces and a trailing dot pass, and on Windows `: * ? " < > |` and device names. Refuse them in `Validate`.
- The archive name is chosen, then renamed onto: two loggers on one path replace each other's archive. `link` then `unlink`, or `renameat2` with `RENAME_NOREPLACE`.
- `Config` holds KB only, and a caller multiplying MB by hand overflows before `Validate`: the builder's range check as methods on `Config`.
- Nothing checks who may write the log directory or what sits at the log path before `ApplyConfig` creates both. An exported check that makes nothing: an existing directory others cannot write, an existing path a regular file; `ApplyConfig` runs it too. Windows reports every directory as writable by all.
- A log directory removed under a running logger is not made again: records go to the unlinked file uncounted, then drop. Recreate it where the removed file is reopened.
- A file of the cleanup scope that cannot be removed (immutable, or another owner's in a sticky directory) is reported at every disk check, and when such files alone exceed the total the active file is still rotated and deleted, to no effect. Report it once an episode, and rotate the active file out only when its size covers what is still over.
