# Logging Guide

## Levels

Levels are numbers; a record is emitted at or above the configured `level`.

- `LevelTrace` -8: detail below debugging, logged with `LogContext`
- `LevelDebug` -4: debugging detail
- `LevelInfo` 0: normal operation, the default threshold
- `LevelWarn` 4: unexpected but handled conditions
- `LevelError` 8: failures

```go
logger.ApplyConfigString("level=debug") // or level=-4
logger.SetLevel(log.LevelWarn)          // at once, without a restart
```

## Fields

The plain methods keep arguments positional. For named fields, declare key/value arguments with `FlagKV`, or pass a map to `LogStructured`:

```go
logger.Info("User login", "user_id", 42, "ip", "192.0.2.10")
logger.LogContext(log.Context{}, logger.Flags()|log.FlagKV, log.LevelInfo, 0, "msg", "User login", "user_id", 42)
logger.LogStructured(log.LevelInfo, "API request", map[string]any{"method": "POST", "duration_ms": 12})
```

```
{"time":"2026-11-29T04:20:08.375641995Z","level":"INFO","fields":["User login","user_id",42,"ip","192.0.2.10"]}
{"time":"2026-11-29T04:20:08.37564273Z","level":"INFO","fields":{"msg":"User login","user_id":42}}
{"time":"2026-11-29T04:20:08.375643835Z","level":"INFO","message":"API request","fields":{"duration_ms":12,"method":"POST"}}
```

`FlagKV` falls back to positional output when the arguments are not alternating string keys and values. Errors, Stringers and `time.Time` values are written as text, integers of every width, `int32` and runes included, as numbers.

## Context

`SetContextKeys` names the keys of a `Context`'s tag and counters; `LogContext` stamps a record with one. A key with an empty name is omitted, and the tag is omitted when empty.

```go
logger.SetContextKeys("conn", "seq")
logger.LogContext(log.Context{Tag: "c7", Vals: [3]uint64{12}}, logger.Flags()|log.FlagKV, log.LevelWarn, 0, "msg", "slow read")
```

```
{"time":"2026-11-29T04:20:08.375644179Z","level":"WARN","conn":"c7","seq":12,"fields":{"msg":"slow read"}}
2026-11-29T04:20:08.375231661Z WARN conn=c7 seq=12 msg="slow read"
```

Choose context keys distinct from `time`, `level`, `trace`, `message` and `fields`.

## Formats

- `txt`: human-readable; a value that is empty, or holds spaces, quotes, shell and syntax characters or non-printable runes, is quoted

  ```
  2026-11-29T04:20:08.375228413Z INFO "User login" user_id 42 ip 192.0.2.10
  ```

- `json`: one object per line, shown above
- `raw`, the default: the arguments space-separated with no metadata, then one newline unless they end in one already; `Write` writes its arguments exactly, bypassing format and sanitization and adding no newline, for a host that frames its own output

Like json, txt escapes after the sanitization policy: a quoted value escapes `"`, `\`, control characters and the line separators U+2028 and U+2029 as a JSON string does, so a record is one line whatever the policy. `sanitization=txt` hex-encodes non-printable runes before that, see [formatting](formatting.md).

## Traces

The trace methods and `trace_depth` name the calling functions, outermost first, starting at the caller of the logging method:

```go
func processPayment(amount float64) {
	logger.InfoTrace(1, "Processing payment", "amount", amount)
	validate(amount)
}

func validate(amount float64) {
	logger.ErrorTrace(2, "Payment validation failed", "amount", amount)
}
```

```
2026-11-29T04:20:08.375238709Z INFO processPayment "Processing payment" amount 99.99
2026-11-29T04:20:08.375244563Z ERROR processPayment -> validate "Payment validation failed" amount -10
```

## Internal Errors

Failures inside the logger (rotation, sync, cleanup, console writes) are diagnostics, not records. They go to the `SetErrorHandler` handler, or to stderr with `internal_errors_to_stderr=true`, and are dropped otherwise. A low disk is also reported once as an ERROR record on the console.
