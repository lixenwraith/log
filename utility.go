package log

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/lixenwraith/log/formatter"
)

// callers fills pcs with depth frames of the calling goroutine, innermost
// first. Their names take far longer: traceNames, on the processor.
func callers(pcs []uintptr, depth int64, skip int) []uintptr {
	if depth <= 0 || depth > 10 {
		return pcs[:0]
	}
	pcs = slices.Grow(pcs[:0], int(depth))[:depth]
	return pcs[:runtime.Callers(skip+1, pcs)] // +1 because Callers includes its own frame
}

// maxKeptNames bounds the frames whose names a processor keeps
const maxKeptNames = 4096

// traceNames returns the function call trace of the frames callers took. Each
// is named once and found after that: a program logs from the same places.
func (l *Logger) traceNames(pcs []uintptr) string {
	if len(pcs) == 0 {
		return ""
	}
	trace := make([]string, len(pcs))
	for i, pc := range pcs {
		name, ok := l.names[pc]
		if !ok {
			if l.names == nil || len(l.names) == maxKeptNames {
				l.names = make(map[uintptr]string)
			}
			name = frameName(pc)
			l.names[pc] = name
		}
		trace[len(pcs)-1-i] = name // caller -> callee order
	}
	return strings.Join(trace, " -> ")
}

// frameName is the name a trace gives the function of the frame at pc
func frameName(pc uintptr) string {
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	prefix, name, found := strings.CutLast(filepath.Base(frame.Function), ".")
	if !found {
		name = prefix
	}
	digits, ok := strings.CutPrefix(name, "func")
	if ok && digits != "" && !strings.ContainsFunc(digits, func(r rune) bool { return !unicode.IsDigit(r) }) {
		return fmt.Sprintf("(anonymous in %s)", prefix)
	}
	return name
}

// errNoFile is a write's error where a failed rotation left no file
var errNoFile = fmtErrorf("no log file could be opened")

// fmtErrorf wraps fmt.Errorf with a "log: " prefix
func fmtErrorf(format string, args ...any) error {
	if !strings.HasPrefix(format, "log: ") {
		format = "log: " + format
	}
	return fmt.Errorf(format, args...)
}

// parseKeyValue splits a "key=value" string into its components
func parseKeyValue(arg string) (string, string, error) {
	parts := strings.SplitN(strings.TrimSpace(arg), "=", 2)
	if len(parts) != 2 {
		return "", "", fmtErrorf("invalid format in override string '%s', expected key=value", arg)
	}
	key := strings.TrimSpace(parts[0])
	value := strings.TrimSpace(parts[1])
	if key == "" {
		return "", "", fmtErrorf("key cannot be empty in override string '%s'", arg)
	}
	return key, value, nil
}

// Level converts level string to numeric constant
func Level(levelStr string) (int64, error) {
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "trace":
		return LevelTrace, nil
	case "debug":
		return LevelDebug, nil
	case "info":
		return LevelInfo, nil
	case "warn":
		return LevelWarn, nil
	case "error":
		return LevelError, nil
	case "proc":
		return LevelProc, nil
	case "disk":
		return LevelDisk, nil
	case "sys":
		return LevelSys, nil
	default:
		return 0, fmtErrorf("invalid level string: '%s' (use trace, debug, info, warn, error, proc, disk, sys)", levelStr)
	}
}

// LevelToString renders a level constant as its display name
func LevelToString(level int64) string { return formatter.LevelToString(level) }
