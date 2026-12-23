package compat

import (
	"context"
	"log/slog"
	"slices"

	"github.com/lixenwraith/log"
)

// SlogHandler is a log/slog handler over a Logger. Its records are keyed: the
// message under "msg", then each attribute, a group's under dotted keys as
// slog's text handler names them.
type SlogHandler struct {
	logger *log.Logger
	group  string // the open groups, each closed by a dot
	attrs  []any  // WithAttrs' keys and values
}

func NewSlogHandler(logger *log.Logger) *SlogHandler {
	return &SlogHandler{logger: logger}
}

// slogLevel keeps slog's numbers, which are the logger's up to Error; the
// heartbeat levels lie above it, so a higher slog level logs as Error
func slogLevel(level slog.Level) int64 {
	return min(int64(level), log.LevelError)
}

func (h *SlogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return h.logger.Enabled(slogLevel(level))
}

// Handle queues the record: the logger stamps its own time, and leaves it out
// of a record that carries none
func (h *SlogHandler) Handle(_ context.Context, r slog.Record) error {
	flags := h.logger.Flags() | log.FlagKV
	if r.Time.IsZero() {
		flags |= log.FlagNoTimestamp
	}
	var room [16]any // on the stack: the logger copies what it queues
	args := slices.Grow(room[:0], 2+len(h.attrs)+2*r.NumAttrs())
	args = append(append(args, "msg", r.Message), h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		args = appendSlogAttr(args, h.group, a)
		return true
	})
	h.logger.LogContext(log.Context{}, flags, slogLevel(r.Level), 0, args...)
	return nil
}

func (h *SlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := *h
	next.attrs = slices.Clip(h.attrs)
	for _, a := range attrs {
		next.attrs = appendSlogAttr(next.attrs, h.group, a)
	}
	return &next
}

func (h *SlogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.group += name + "."
	return &next
}

// appendSlogAttr follows slog's rules for handlers: an empty attribute or group
// is dropped, and a group without a key is inlined
func appendSlogAttr(args []any, group string, a slog.Attr) []any {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() != slog.KindGroup {
		if a.Equal(slog.Attr{}) {
			return args
		}
		return append(args, group+a.Key, a.Value.Any())
	}
	if a.Key != "" {
		group += a.Key + "."
	}
	for _, member := range a.Value.Group() {
		args = appendSlogAttr(args, group, member)
	}
	return args
}
