package compat

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/lixenwraith/log"
)

// FiberAdapter implements Fiber's log.CommonLogger and io.Writer over a Logger
type FiberAdapter struct {
	logger       *log.Logger
	fatalHandler func(msg string)
	panicHandler func(msg string)
}

func NewFiberAdapter(logger *log.Logger, opts ...FiberOption) *FiberAdapter {
	adapter := &FiberAdapter{
		logger: logger,
		fatalHandler: func(msg string) {
			os.Exit(1)
		},
		panicHandler: func(msg string) {
			panic(msg)
		},
	}

	for _, opt := range opts {
		opt(adapter)
	}

	return adapter
}

type FiberOption func(*FiberAdapter)

func WithFiberFatalHandler(handler func(string)) FiberOption {
	return func(a *FiberAdapter) {
		a.fatalHandler = handler
	}
}

func WithFiberPanicHandler(handler func(string)) FiberOption {
	return func(a *FiberAdapter) {
		a.panicHandler = handler
	}
}

// FiberLogger is the FiberAdapter that Fiber's log.SetLogger takes. This module
// imports no Fiber, so the caller names the types Fiber's AllLogger uses: L is
// log.Level, C log.CommonLogger and X the WithContext parameter, any in Fiber v3
// and context.Context in v2.
type FiberLogger[L ~int, X, C any] struct{ *FiberAdapter }

// fiberLevels is the threshold for each Fiber level, Trace to Panic; Fatal and
// Panic records log at Error
var fiberLevels = [...]int64{log.LevelTrace, log.LevelDebug, log.LevelInfo, log.LevelWarn,
	log.LevelError, log.LevelError, log.LevelError}

func (f FiberLogger[L, X, C]) SetLevel(level L) {
	if level >= 0 && int(level) < len(fiberLevels) {
		f.logger.SetLevel(fiberLevels[level])
	}
}

func (f FiberLogger[L, X, C]) SetOutput(w io.Writer) {
	f.logger.SetConsoleWriter(w)
}

func (f FiberLogger[L, X, C]) Logger() *log.Logger {
	return f.logger
}

// WithContext returns f unchanged: a record has no slot for a request context
func (f FiberLogger[L, X, C]) WithContext(X) C {
	return any(f).(C)
}

func (a *FiberAdapter) Trace(v ...any) {
	if a.logger.Enabled(log.LevelTrace) {
		a.logger.LogKV(log.LevelTrace, "msg", fmt.Sprint(v...), "source", "fiber")
	}
}

func (a *FiberAdapter) Debug(v ...any) {
	if !a.logger.Enabled(log.LevelDebug) {
		return
	}
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelDebug, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Info(v ...any) {
	if !a.logger.Enabled(log.LevelInfo) {
		return
	}
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelInfo, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Warn(v ...any) {
	if !a.logger.Enabled(log.LevelWarn) {
		return
	}
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelWarn, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Error(v ...any) {
	if !a.logger.Enabled(log.LevelError) {
		return
	}
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Fatal(v ...any) {
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber", "fatal", true)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.fatalHandler != nil {
		a.fatalHandler(msg)
	}
}

func (a *FiberAdapter) Panic(v ...any) {
	msg := fmt.Sprint(v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber", "panic", true)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.panicHandler != nil {
		a.panicHandler(msg)
	}
}

// Write lets the adapter serve as the logger middleware's Stream (Output in Fiber v2)
func (a *FiberAdapter) Write(p []byte) (n int, err error) {
	msg := string(p)
	if len(msg) > 0 && msg[len(msg)-1] == '\n' {
		msg = msg[:len(msg)-1]
	}
	a.logger.LogKV(log.LevelInfo, "msg", msg, "source", "fiber")
	return len(p), nil
}

func (a *FiberAdapter) Tracef(format string, v ...any) {
	if a.logger.Enabled(log.LevelTrace) {
		a.logger.LogKV(log.LevelTrace, "msg", fmt.Sprintf(format, v...), "source", "fiber")
	}
}

func (a *FiberAdapter) Debugf(format string, v ...any) {
	if !a.logger.Enabled(log.LevelDebug) {
		return
	}
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelDebug, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Infof(format string, v ...any) {
	if !a.logger.Enabled(log.LevelInfo) {
		return
	}
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelInfo, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Warnf(format string, v ...any) {
	if !a.logger.Enabled(log.LevelWarn) {
		return
	}
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelWarn, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Errorf(format string, v ...any) {
	if !a.logger.Enabled(log.LevelError) {
		return
	}
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber")
}

func (a *FiberAdapter) Fatalf(format string, v ...any) {
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber", "fatal", true)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.fatalHandler != nil {
		a.fatalHandler(msg)
	}
}

func (a *FiberAdapter) Panicf(format string, v ...any) {
	msg := fmt.Sprintf(format, v...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "fiber", "panic", true)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.panicHandler != nil {
		a.panicHandler(msg)
	}
}

func (a *FiberAdapter) Tracew(msg string, keysAndValues ...any) {
	if !a.logger.Enabled(log.LevelTrace) {
		return
	}
	fields := make([]any, 0, len(keysAndValues)+4)
	fields = append(fields, "msg", msg, "source", "fiber")
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelTrace, fields...)
}

func (a *FiberAdapter) Debugw(msg string, keysAndValues ...any) {
	if !a.logger.Enabled(log.LevelDebug) {
		return
	}
	fields := make([]any, 0, len(keysAndValues)+4)
	fields = append(fields, "msg", msg, "source", "fiber")
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelDebug, fields...)
}

func (a *FiberAdapter) Infow(msg string, keysAndValues ...any) {
	if !a.logger.Enabled(log.LevelInfo) {
		return
	}
	fields := make([]any, 0, len(keysAndValues)+4)
	fields = append(fields, "msg", msg, "source", "fiber")
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelInfo, fields...)
}

func (a *FiberAdapter) Warnw(msg string, keysAndValues ...any) {
	if !a.logger.Enabled(log.LevelWarn) {
		return
	}
	fields := make([]any, 0, len(keysAndValues)+4)
	fields = append(fields, "msg", msg, "source", "fiber")
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelWarn, fields...)
}

func (a *FiberAdapter) Errorw(msg string, keysAndValues ...any) {
	if !a.logger.Enabled(log.LevelError) {
		return
	}
	fields := make([]any, 0, len(keysAndValues)+4)
	fields = append(fields, "msg", msg, "source", "fiber")
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelError, fields...)
}

func (a *FiberAdapter) Fatalw(msg string, keysAndValues ...any) {
	fields := make([]any, 0, len(keysAndValues)+6)
	fields = append(fields, "msg", msg, "source", "fiber", "fatal", true)
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelError, fields...)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.fatalHandler != nil {
		a.fatalHandler(msg)
	}
}

func (a *FiberAdapter) Panicw(msg string, keysAndValues ...any) {
	fields := make([]any, 0, len(keysAndValues)+6)
	fields = append(fields, "msg", msg, "source", "fiber", "panic", true)
	fields = append(fields, keysAndValues...)
	a.logger.LogKV(log.LevelError, fields...)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.panicHandler != nil {
		a.panicHandler(msg)
	}
}
