# Agent Notes

- The gates cross-build FreeBSD, wasm and Windows only. `syscall.Statfs` exists on Linux, macOS, FreeBSD, DragonFly and AIX alone (OpenBSD names its fields `F_bavail`, `F_bsize`; NetBSD, Solaris and illumos lack it): after touching a platform file or adding a syscall, also build `GOOS=openbsd`, `netbsd`, `solaris` and `illumos`.
- `emit` skips three frames: `getTrace`, `emit` and the exported method. Every exported logging method calls `emit` itself; one that calls another (`LogContext`) puts itself in the trace instead of its caller.
- Errors get their `log: ` prefix from `fmtErrorf`. Return a helper's error as it is rather than wrapping it in another `fmtErrorf("...: %w")`, which repeats the prefix; `internalLog` strips it from error arguments. A test of the prefix looks for `": log: "`: counting `"log: "` also counts file names ending in `.log`.
- A test that drives processor-only state (`l.watch`, `rotateLogFile`, cleanup) stops the logger first, or never starts it, so the processor goroutine does not race it.
