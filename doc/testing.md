# Testing and Performance

Use Go 1.27.1 or later. The module has no external dependencies.

```sh
go vet ./...
go test -race -count=1 -timeout=3m ./...
go test -race -run 'TestStress' -count=10 -timeout=3m .
```

`stress_test.go` uses fixed record counts and synchronized starts: it checks the exact queue overflow, unique IDs, processed-plus-dropped accounting across lifecycle changes, and byte preservation across rotations, with no throughput threshold and no timed soak. Heartbeat and adaptive-timer tests use `testing/synctest` or explicit state transitions instead of wall-clock sleeps.

Benchmarks run separately:

```sh
go test ./... -run '^$' -bench . -benchmem -count=5
```

Fuzz targets cover malformed UTF-8, control characters, keys, custom timestamp layouts, numeric edge cases, structured marshal failures, the sanitizer's ASCII index against its rules, and printf argument association. Each runs on its own:

```sh
go test ./sanitizer -run '^$' -fuzz '^FuzzSanitize$' -fuzztime=30s -parallel=2
go test ./sanitizer -run '^$' -fuzz '^FuzzSerializerJSON$' -fuzztime=30s -parallel=2
go test ./sanitizer -run '^$' -fuzz '^FuzzIndexAgreesWithRules$' -fuzztime=30s -parallel=2
go test ./formatter -run '^$' -fuzz '^FuzzFormatJSON$' -fuzztime=30s -parallel=2
go test ./formatter -run '^$' -fuzz '^FuzzFormatTextPolicy$' -fuzztime=30s -parallel=2
go test ./compat -run '^$' -fuzz '^FuzzParseFormat$' -fuzztime=30s -parallel=2
```

Every committed seed, minimized failures under `testdata/fuzz` included, runs in ordinary `go test`.

The GitHub workflow runs on pushes and pull requests: formatting, vet, race detection, repeated lifecycle and stress workloads, every fuzz target for a bounded time, and builds for FreeBSD, Windows and browser WASM. Tests run on Linux only; a cross build does not test another system's runtime behaviour. Free-space checks and the non-blocking, no-follow opens are platform files: build for OpenBSD, NetBSD and Solaris too when changing them.
