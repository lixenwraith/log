package log

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// getCurrentLogChannel returns the active record channel, nil when detached
func (l *Logger) getCurrentLogChannel() chan logRecord {
	ch, _ := l.state.ActiveLogChannel.Load().(chan logRecord)
	return ch
}

// getFlags returns the cached default record flags
func (l *Logger) getFlags() int64 {
	return l.state.Flags.Load()
}

// sendLogRecord never waits for queue capacity or I/O. The short read lock
// ensures Stop cannot finish draining while a producer still holds the old queue.
func (l *Logger) sendLogRecord(record logRecord) {
	l.sendMu.RLock()
	defer l.sendMu.RUnlock()
	if l.state.LoggerDisabled.Load() {
		l.handleFailedSend()
		return
	}
	ch := l.getCurrentLogChannel()
	select {
	case ch <- record:
	default:
		l.handleFailedSend()
	}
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
	var trace string
	if depth > 0 {
		const skipTrace = 3 // getTrace, emit and the exported entry point
		trace = getTrace(depth, skipTrace)
	}

	l.sendLogRecord(logRecord{
		Ctx:       ctx,
		Flags:     flags,
		TimeStamp: time.Now(),
		Level:     level,
		Trace:     trace,
		Args:      slices.Clone(args),
	})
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
