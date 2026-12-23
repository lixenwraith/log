# Testing and Performance

Use Go 1.27.1 or later. The module has no external dependencies.

```sh
go vet ./...
go test -race -count=1 -timeout=3m ./...
go test -race -run 'TestStress' -count=10 -timeout=3m .
```

`stress_test.go` uses fixed record counts and synchronized starts: it checks the exact queue overflow, unique IDs, processed-plus-dropped accounting across lifecycle changes, and byte preservation across rotations, with no throughput threshold and no timed soak; `queue_test.go` checks each producer's order while the queue closes under it. Heartbeat and adaptive-timer tests use `testing/synctest` or explicit state transitions instead of wall-clock sleeps.

Benchmarks run separately:

```sh
go test ./... -run '^$' -bench . -benchmem -count=5
```

`BenchmarkLogger*` and `BenchmarkConcurrentLogging` are the caller's side, `BenchmarkProcessRecords` the processor's, `BenchmarkAppendFormat` formatting alone. What a host pays, read before and after the lock-free queue and the shared writes on four 2.8 GHz virtual cores, ext4 and Go 1.27.5, medians of alternating runs (a KB is 1,000 bytes):

```
                                                       v0.5.1    v0.6.0
heap of a started logger, buffer_size 1024             141 KB     25 KB
heap of a started logger, buffer_size 8192            1059 KB     82 KB
CPU an idle logger takes, flush_interval_ms 50       6.5 ms/s  0.4 ms/s
burst of 4 producers, none lost, time a record        3950 ns   1300 ns
burst of 4 producers, none lost, CPU a record         5610 ns   3020 ns
call that a full queue refuses, 4 producers           1920 ns    810 ns
call, a producer with one each 5 us, median            440 ns    290 ns
the same with GOMAXPROCS 64                            500 ns    330 ns
call, 4 producers with one each 20 us, p99.9            79 us     46 us
call traced 10 frames                                  7.9 us    2.1 us
allocations a call at a steady rate, arguments apart        1         0
json record of 5 arguments, formatting                 410 ns    240 ns
txt record of 5 arguments, formatting                  440 ns    230 ns
structured record of 5 fields, formatting             5200 ns   2400 ns
structured record of 5 fields, allocations                 16         4
garbage in 10 s, 500 records/s beside 300 log files   13.0 MB    0.5 MB
```

A lone record at a low rate costs what it did: the goroutine switch and the fsync that follow it outweigh the rest. A burst that outruns the processor allocates the records that wait beyond the 256 a queue keeps for another use, some 150 bytes each beside their arguments, where the channel held room for them all along.

Fuzz targets cover malformed UTF-8, control characters, keys, custom timestamp layouts, numeric edge cases, structured marshal failures, the sanitizer's byte classes against its rules, and printf argument association. Each runs on its own:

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
