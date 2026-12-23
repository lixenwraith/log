package log

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// getFlags returns the cached default record flags
func (l *Logger) getFlags() int64 {
	return l.state.Flags.Load()
}

// newRecord makes a record stamped now, with a copy of args
func newRecord(flags, level int64, args []any) *logRecord {
	return new(logRecord).fill(flags, level, args)
}

// fill stamps an empty record now and gives it a copy of args
func (r *logRecord) fill(flags, level int64, args []any) *logRecord {
	r.TimeStamp, r.Flags, r.Level = time.Now(), flags, level
	r.Args = append(r.Args, args...)
	return r
}

// sendLogRecord queues record, which it takes over, or counts it as dropped.
// It never waits, for queue capacity or I/O.
func (l *Logger) sendLogRecord(record *logRecord) {
	r := l.state.run.Load()
	if r != nil && !l.state.LoggerDisabled.Load() && r.push(record) {
		return
	}
	if r != nil {
		r.free(record)
	}
	l.handleFailedSend()
}

// handleFailedSend increments drop counters
func (l *Logger) handleFailedSend() {
	l.state.DroppedLogs.Add(1)      // Interval counter
	l.state.TotalDroppedLogs.Add(1) // Total counter
}

// emit builds and queues a record; the caller has already passed the level
// gate. Every exported logging method calls it itself, so a trace starts at
// that method's caller.
func (l *Logger) emit(ctx Context, flags, level, depth int64, args []any) {
	// A record a full queue will refuse costs no trace, time or copy
	r := l.state.run.Load()
	if r == nil || r.refuses(r.tail.Load()) {
		l.handleFailedSend()
		return
	}
	record := r.record().fill(flags, level, args)
	record.Ctx = ctx
	if depth > 0 {
		const skipTrace = 3 // callers, emit and the exported entry point
		record.pcs = callers(record.pcs, depth, skipTrace)
	}
	l.sendLogRecord(record)
}

// internalLog reports logger diagnostics to the registered handler, or to
// stderr unless internal_errors_to_stderr is off. Hosts owning a terminal must
// register a handler.
// The message carries the "log: " prefix once, not again for each error in it.
func (l *Logger) internalLog(format string, args ...any) {
	if !strings.HasPrefix(format, "log: ") {
		format = "log: " + format
	}
	for i, arg := range args {
		if err, ok := arg.(error); ok {
			args[i] = strings.TrimPrefix(err.Error(), "log: ")
		}
	}

	if h := l.errHandler.Load(); h != nil {
		(*h)(strings.TrimRight(fmt.Sprintf(format, args...), "\n"))
		return
	}

	if !l.getConfig().InternalErrorsToStderr {
		return
	}
	fmt.Fprintf(os.Stderr, format, args...)
}
