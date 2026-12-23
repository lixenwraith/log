# Formatting and Sanitization

The logger's `formatter` and `sanitizer` packages are usable on their own.

## Formatter

```go
s := sanitizer.New().Policy(sanitizer.PolicyTxt)
f := formatter.New(s).Type("json").TimestampFormat(time.RFC3339).ShowLevel(true).ShowTimestamp(true)

data := f.Format(formatter.FlagDefault, time.Now(), 0, "", []any{"User logged in", "user_id", 42})
```

Configure a formatter before sharing it; configuration is not synchronized.

- Buffered, one goroutine only: `Format`, `FormatCtx`, `FormatWithOptions`, `FormatValue`, `FormatArgs`. They reuse an internal buffer; the slice returned is valid until the next buffered call, so copy it (`bytes.Clone`) before keeping it or handing it to another goroutine.
- Append, safe for concurrent use: `AppendFormat`, `AppendFormatCtx`, `AppendFormatWithOptions`, `AppendFormatWithOptionsCtx`, `AppendValue`, `AppendArgs`. They write to the caller's buffer, for async sinks and many goroutines.

```go
const (
	FlagRaw            int64 = 0b0001    // bypass formatting and sanitization
	FlagShowTimestamp  int64 = 0b0010    // show the timestamp
	FlagShowLevel      int64 = 0b0100    // show the level
	FlagStructuredJSON int64 = 0b1000    // message and a marshaled fields map
	FlagNoTimestamp    int64 = 0b010000  // hide the timestamp
	FlagNoLevel        int64 = 0b100000  // hide the level
	FlagKV             int64 = 0b1000000 // alternating string keys and values
	FlagDefault              = FlagShowTimestamp | FlagShowLevel
)
```

In `Format` and `AppendFormat`, a `No` flag hides, a `Show` flag shows, and neither leaves the configured default; `No` wins a conflict. The `WithOptions` variants ignore the configured defaults: an unset `Show` bit means hidden. A raw record ends in one newline unless its values end in one already, and `FlagRaw` adds none. An unknown format falls back to `txt`. `LevelToString` names a level: `LevelToString(4)` is `"WARN"`.

Values: strings and byte slices go through the sanitizer; integers of every width, `int32` and runes included, are numbers; non-finite floats are the strings `"NaN"`, `"+Inf"` and `"-Inf"`; errors, Stringers and `time.Time` are text. Other values are formatted with `%+v`, bounded to 64 levels and 10,000 visited values: a cycle or a larger graph becomes `<cyclic or oversized value>`, under `FlagRaw` too. Custom formatting and marshal methods must terminate and be safe for shared use.

## Sanitizer

```go
s := sanitizer.New().Policy(sanitizer.PolicyJSON)
clean := s.Sanitize("hello\nworld") // "hello\\nworld"

s = sanitizer.New().
	Rule(sanitizer.FilterControl, sanitizer.TransformHexEncode).
	Rule(sanitizer.FilterShellSpecial, sanitizer.TransformStrip)
clean = s.Sanitize("cmd; echo test") // "cmd echo test"
```

Rules apply in the order added; the first that matches a rune decides it. A rule with no known transform keeps its rune.

- Policies
  - `PolicyRaw`: no change
  - `PolicyTxt`: hex-encodes non-printable runes as `<XX>`, and `<` itself as `<3c>`, so every `<` in the output starts a genuine marker
  - `PolicyJSON`: escapes control characters with JSON backslashes
  - `PolicyShell`: strips shell metacharacters (`` ` $ ; | & > < ( ) # ' " \ * ? [ ] { } ~ ! ``), whitespace and control characters; a lossy filter for logged values, not quoting for a shell command, which takes its arguments through exec argv
- Filters: `FilterNonPrintable` (`strconv.IsPrint` false), `FilterControl` (`unicode.IsControl`), `FilterWhitespace` (`unicode.IsSpace`), `FilterShellSpecial` (the metacharacters above), `FilterLineSeparator` (U+2028 and U+2029, line breaks to many readers)
- Transforms: `TransformStrip`, `TransformHexEncode` (`<XXYY>`, the rune's UTF-8 bytes), `TransformJSONEscape` (JSON's escape of a quote, a backslash, a control character or a line separator; any other rune is kept)
- `RuleFunc(fn func(rune) bool, transform)`: a predicate rule; it must depend on its rune alone, as ASCII runes are classified once when a rule is added, and be safe for concurrent use when the sanitizer is shared

A configured sanitizer is immutable: `Sanitize` and `AppendSanitize` are safe for concurrent use, and `Sanitize` returns its input without allocating when no rule matches. Malformed UTF-8 is replaced before the rules run, so stripping cannot join invalid fragments into a control rune; a sanitizer without rules preserves bytes.

`NewSerializer(format, s)` writes values for a format: `WriteString` sanitizes and then quotes as the format needs, `WriteBytes` does the same for a byte slice, without an allocation for a clean one, `WriteNumber`, `WriteBool`, `WriteNil`, `WriteComplex`, and `WriteJSON`, which marshals with `encoding/json` and sanitizes every string in the result, object keys included. Beside `txt`, `json` and `raw`, the format `bare` is txt without its quotes, for a field its place marks.

## Transport Escaping

The sanitizer transforms content; the txt and json formats then apply one transport quoting whatever the policy, so a value can never break its record. A quoted string escapes `"`, `\`, control characters and the line separators U+2028 and U+2029 as JSON escapes them, and replaces each malformed byte with U+FFFD; other multi-byte UTF-8 passes unescaped.

- `json`: every string is quoted, keys and custom timestamp layouts included, so the output is always valid JSON
- `txt`: a value or key that is empty, or holds spaces, quotes, shell or syntax characters, or non-printable runes (U+FFFD included), is quoted, so a quoted txt value is a valid JSON string. The timestamp and trace are written `bare`: never quoted, their backslashes, control characters and line separators escaped the same way. A txt record is one line
- `raw`: no transport encoding; the policy's output is written as it is

Policies over the transport, shown for json and alike for txt:

- `sanitization=raw`: transport escaping only, for output machines read
- `sanitization=txt`: non-printable runes appear as `<XX>` inside the strings, bidi controls and invisible characters among them, which the transport leaves alone; consider it for logs people read
- `sanitization=json`: escapes twice, a newline becomes a visible `\\n`

In json, `FlagStructuredJSON` marshals the fields map with `encoding/json`, keeping value types, sorted keys and Marshal's escapes; a string holding DEL or a C1 control, which Marshal leaves raw, is quoted again as above. A marshal failure, non-finite floats among them, becomes a `fields._marshal_error` string.

A content policy can make distinct keys equal; choose keys that differ in more than the characters it rewrites.
