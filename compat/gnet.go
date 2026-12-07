package compat

import (
	"fmt"
	"os"
	"time"

	"github.com/lixenwraith/log"
)

// GnetAdapter implements gnet's logging.Logger over a Logger
type GnetAdapter struct {
	logger       *log.Logger
	fatalHandler func(msg string)
}

func NewGnetAdapter(logger *log.Logger, opts ...GnetOption) *GnetAdapter {
	adapter := &GnetAdapter{
		logger: logger,
		fatalHandler: func(msg string) {
			os.Exit(1) // Default behavior matches gnet expectations
		},
	}

	for _, opt := range opts {
		opt(adapter)
	}

	return adapter
}

type GnetOption func(*GnetAdapter)

func WithFatalHandler(handler func(string)) GnetOption {
	return func(a *GnetAdapter) {
		a.fatalHandler = handler
	}
}

func (a *GnetAdapter) Debugf(format string, args ...any) {
	if !a.logger.Enabled(log.LevelDebug) {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.logger.LogKV(log.LevelDebug, "msg", msg, "source", "gnet")
}

func (a *GnetAdapter) Infof(format string, args ...any) {
	if !a.logger.Enabled(log.LevelInfo) {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.logger.LogKV(log.LevelInfo, "msg", msg, "source", "gnet")
}

func (a *GnetAdapter) Warnf(format string, args ...any) {
	if !a.logger.Enabled(log.LevelWarn) {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.logger.LogKV(log.LevelWarn, "msg", msg, "source", "gnet")
}

func (a *GnetAdapter) Errorf(format string, args ...any) {
	if !a.logger.Enabled(log.LevelError) {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "gnet")
}

func (a *GnetAdapter) Fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	a.logger.LogKV(log.LevelError, "msg", msg, "source", "gnet", "fatal", true)

	_ = a.logger.Flush(100 * time.Millisecond)

	if a.fatalHandler != nil {
		a.fatalHandler(msg)
	}
}
