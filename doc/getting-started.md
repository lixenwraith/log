# Getting Started

## Installation

Requires Go 1.27.1 or later. The module imports only the standard library.

```bash
go get github.com/lixenwraith/log
```

`Config` carries `toml` tags, so a TOML loader such as `github.com/lixenwraith/config` can fill it; there `level` is a number and `file_mode` an octal integer, `0o640`.

## Basic Usage

A logger is an instance: configure it, start it, log, and shut it down.

```go
package main

import (
	"fmt"

	"github.com/lixenwraith/log"
)

func main() {
	logger := log.NewLogger()

	// File output is off by default; txt adds the time and level raw leaves out
	err := logger.ApplyConfigString("directory=/var/log/myapp", "enable_file=true", "format=txt")
	if err != nil {
		panic(fmt.Errorf("failed to apply logger config: %w", err))
	}
	defer logger.Shutdown()

	if err = logger.Start(); err != nil {
		panic(fmt.Errorf("failed to start logger: %w", err))
	}

	logger.Info("Application started")
	logger.Debug("Debug mode enabled", "verbose", true) // below the default info level
	logger.Error("Error occurred", "code", 500)
}
```

## Builder

The [builder](builder.md) sets the same configuration through chained calls and reports every invalid setting at `Build`:

```go
logger, err := log.NewBuilder().
	Directory("/var/log/myapp").
	LevelString("info").
	Format("json").
	EnableFile(true).
	MaxSizeMB(10).
	MaxTotalSizeMB(100). // a total holds at least one file
	HeartbeatLevel(1).
	HeartbeatIntervalS(300).
	Build()
if err != nil {
	return fmt.Errorf("logger build failed: %w", err)
}
defer logger.Shutdown(5 * time.Second)

if err := logger.Start(); err != nil {
	return fmt.Errorf("logger start failed: %w", err)
}
logger.Info("Application started", "version", "1.0.0", "pid", os.Getpid())
```

## Service Pattern

```go
type Service struct {
	logger *log.Logger
}

func NewService() (*Service, error) {
	logger := log.NewLogger()
	err := logger.ApplyConfigString("directory=/var/log/service", "name=service", "enable_file=true", "format=json")
	if err != nil {
		return nil, fmt.Errorf("logger init failed: %w", err)
	}
	if err := logger.Start(); err != nil {
		_ = logger.Shutdown()
		return nil, err
	}
	return &Service{logger: logger}, nil
}

func (s *Service) Close() error {
	return s.logger.Shutdown(5 * time.Second)
}
```

## Next Steps

- [Configuration options](configuration.md)
- [API reference](api.md)
- [Logging guide](logging.md)
