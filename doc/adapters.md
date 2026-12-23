# Compatibility Adapters

The `compat` package adapts a Logger to log/slog, gnet v2, fasthttp, Fiber v2 and v3. It imports no framework; the application supplies it.

## Shared Logger

Configure and start the logger before handing an adapter to a framework, and shut the framework down before the logger, so its last messages are recorded.

```go
logger, err := log.NewBuilder().
	Directory("/var/log/service").
	EnableFile(true).
	Format("json").
	LevelString("info").
	Build()
if err != nil { return err }
if err := logger.Start(); err != nil {
	_ = logger.Shutdown()
	return err
}
defer logger.Shutdown(5 * time.Second)

builder := compat.NewBuilder().WithLogger(logger)
gnetAdapter, err := builder.BuildGnet()
fastHTTPAdapter, err := builder.BuildFastHTTP()
fiberAdapter, err := builder.BuildFiber()
```

`compat.NewBuilder().WithConfig(cfg)` instead creates and configures a logger at the first build; get it with `GetLogger()` and `Start` it. `WithLogger` takes precedence over `WithConfig`. Builders and options are for one goroutine; finished adapters may be shared.

Adapter records are keyed: the message under `msg` and, from a framework adapter, the framework under `source`.

## slog

`SlogHandler` is a `log/slog` handler; a group's attributes are under dotted keys:

```go
slog.SetDefault(slog.New(compat.NewSlogHandler(logger)))
slog.Info("request", "status", 200, slog.Group("peer", "addr", "192.0.2.10"))
// JSON fields: {"msg":"request","status":200,"peer.addr":"192.0.2.10"}
```

slog's levels are the Logger's up to Error; a higher slog level logs as Error, not as the heartbeat level of its number. The Logger stamps its own time, and omits it from a record whose time is zero.

## gnet

`GnetAdapter` implements `Debugf`, `Infof`, `Warnf`, `Errorf` and `Fatalf`:

```go
err := gnet.Run(eventHandler, "tcp://:9000", gnet.WithLogger(gnetAdapter))
```

`NewStructuredGnetAdapter` extracts `key=%v` and `key: %v` expressions with unindexed, single-argument verbs into fields, keeping the surrounding text in `msg`:

```go
adapter := compat.NewStructuredGnetAdapter(logger)
adapter.Infof("client=%s port=%d", "192.0.2.10", 8080)
// JSON fields: {"client":"192.0.2.10","port":8080,"source":"gnet"}
```

A format with other conversions, argument indexes, width or precision, an escaped percent sign, or a different argument count falls back to the whole `fmt.Sprintf` message: extraction never guesses which argument belongs to a key.

## fasthttp

`FastHTTPAdapter` implements the `Printf` that `fasthttp.Server.Logger` takes:

```go
server := &fasthttp.Server{Handler: requestHandler, Logger: fastHTTPAdapter}
```

The default detector picks the level from a case-insensitive substring of the message:

- `error`, `failed`, `fatal` or `panic`: Error
- `warn` or `deprecated`: Warn
- `debug` or `trace`: Debug
- otherwise: the default level, Info unless `WithDefaultLevel` sets another

It does not read HTTP status numbers. `WithLevelDetector(nil)` disables detection, or supplies a custom function; a result of zero (Info) selects the default level.

```go
adapter := compat.NewFastHTTPAdapter(logger,
	compat.WithDefaultLevel(log.LevelWarn),
	compat.WithLevelDetector(nil),
)
```

## Fiber

`FiberAdapter` implements Fiber's plain (`Info`), printf (`Infof`) and key/value (`Infow`) methods for every level, and `io.Writer` for the logger middleware's `Stream` (`Output` in v2). Trace methods log at `LevelTrace`.

`FiberLogger` adds the rest of Fiber's `AllLogger`, which `log.SetLogger` takes. This module imports no Fiber, so its type parameters name Fiber's types: the level, the `WithContext` parameter (`context.Context` in v2) and `CommonLogger`.

```go
// fiberlog "github.com/gofiber/fiber/v3/log"
fiberlog.SetLogger(compat.FiberLogger[fiberlog.Level, any, fiberlog.CommonLogger]{FiberAdapter: fiberAdapter})
```

Fiber reuses the memory under its strings (`c.Path()`, `c.Get()`) once a handler returns, and a record is formatted later: set Fiber's `Immutable`, or log copies.

`SetLevel` and `SetOutput` act on the shared Logger: its level, with Fatal and Panic at Error, and its console writer. `WithContext` ignores the context.

## Fatal and Panic

Fatal methods enqueue an Error record, try a flush for 100 ms, and call the handler: `os.Exit(1)` by default, and `panic(msg)` for Fiber's panic methods. They do so even when the level suppresses the record, and a flush that times out or fails cannot guarantee the record was written. `WithFatalHandler`, `WithFiberFatalHandler` and `WithFiberPanicHandler` replace a handler; nil disables it.
