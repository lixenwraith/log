package compat

import (
	"fmt"

	"github.com/lixenwraith/log"
)

// Builder creates adapters that share one Logger. A Logger made from WithConfig is
// not started: get it with GetLogger and Start it, before the framework logs.
type Builder struct {
	logger *log.Logger
	logCfg *log.Config
	err    error
}

func NewBuilder() *Builder {
	return &Builder{}
}

// WithLogger takes precedence over WithConfig
func (b *Builder) WithLogger(l *log.Logger) *Builder {
	if l == nil {
		b.err = fmt.Errorf("log/compat: provided logger cannot be nil")
		return b
	}
	b.logger = l
	return b
}

// WithConfig configures the Logger the first build creates; nil means the defaults
func (b *Builder) WithConfig(cfg *log.Config) *Builder {
	b.logCfg = cfg
	return b
}

func (b *Builder) getLogger() (*log.Logger, error) {
	if b.err != nil {
		return nil, b.err
	}

	if b.logger != nil {
		return b.logger, nil
	}

	l := log.NewLogger()
	cfg := b.logCfg
	if cfg == nil {
		cfg = log.DefaultConfig()
	}

	if err := l.ApplyConfig(cfg); err != nil {
		return nil, err
	}

	// Later builds share the created logger
	b.logger = l
	return l, nil
}

func (b *Builder) BuildGnet(opts ...GnetOption) (*GnetAdapter, error) {
	l, err := b.getLogger()
	if err != nil {
		return nil, err
	}
	return NewGnetAdapter(l, opts...), nil
}

func (b *Builder) BuildStructuredGnet(opts ...GnetOption) (*StructuredGnetAdapter, error) {
	l, err := b.getLogger()
	if err != nil {
		return nil, err
	}
	return NewStructuredGnetAdapter(l, opts...), nil
}

func (b *Builder) BuildFastHTTP(opts ...FastHTTPOption) (*FastHTTPAdapter, error) {
	l, err := b.getLogger()
	if err != nil {
		return nil, err
	}
	return NewFastHTTPAdapter(l, opts...), nil
}

func (b *Builder) BuildFiber(opts ...FiberOption) (*FiberAdapter, error) {
	l, err := b.getLogger()
	if err != nil {
		return nil, err
	}
	return NewFiberAdapter(l, opts...), nil
}

func (b *Builder) GetLogger() (*log.Logger, error) {
	return b.getLogger()
}
