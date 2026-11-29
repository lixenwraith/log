# Agent Notes

- The gates cross-build FreeBSD, wasm and Windows only. `syscall.Statfs` exists on Linux, macOS, FreeBSD, DragonFly and AIX alone (OpenBSD names its fields `F_bavail`, `F_bsize`; NetBSD, Solaris and illumos lack it): after touching a platform file or adding a syscall, also build `GOOS=openbsd`, `netbsd`, `solaris` and `illumos`.
- `emit` skips three frames: `getTrace`, `emit` and the exported method. Every exported logging method calls `emit` itself; one that calls another (`LogContext`) puts itself in the trace instead of its caller.
- Errors get their `log: ` prefix from `fmtErrorf`. Return a helper's error as it is rather than wrapping it in another `fmtErrorf("...: %w")`, which repeats the prefix; `internalLog` strips it from error arguments. A test of the prefix looks for `": log: "`: counting `"log: "` also counts file names ending in `.log`.
- A test that drives processor-only state (`l.watch`, `rotateLogFile`, cleanup) stops the logger first, or never starts it, so the processor goroutine does not race it.
- logwisp (github.com/lixenwraith/logwisp, public: clone it read-only) is the main consumer. Its file sink writes framed payloads through `Logger.Write`, so `Write` must add nothing; its format adapter adds a newline only when one is missing; its CI asserts its own log is 0640 under umask 027, and `cmd/lw/cli_test.go` pins txt escaping. Check it before changing framing, quoting or file modes.
- To show a test fails without its fix, stash the source files alone (`git stash push <files>`): a plain `git stash` takes the new test with it.
- Background agents and fuzzing load this 4-core container: benchmark a base against the change from `git archive` copies in the scratchpad, alternating the runs.
