This is a contract, not a suggestion.

This file holds what agents need to know of log alone. The rules every
lixenwraith repository shares are in [AGENTS-COMMON.md](AGENTS-COMMON.md), and
they bind every repository in the task: read them before this file. Line 1 of each
copy is its version; `head -n1 ../*/AGENTS-COMMON.md` lists the copies in the
task's checkouts, and where another lixenwraith repository's copy is higher than
this one's, read that copy first. Where this file and AGENTS-COMMON.md disagree,
this file holds for log.

# log

A buffered, rotating file logger for Go with disk management, operational
heartbeats and framework adapters. [doc/api.md](doc/api.md) is the API reference,
and [doc/todo.md](doc/todo.md) says what is owed.

## Scope

- The module imports only the standard library.

## Gates

`go build ./...`, `go vet ./...`, `gofmt -l` on changed files, `go test` on the
packages the change touches, and the cross builds: `GOOS=freebsd GOARCH=amd64`,
`GOOS=js GOARCH=wasm` and `GOOS=windows GOARCH=amd64` `go build ./...`.
- A change to code a fuzz target reads runs that target a minute
  (`go test -run '^$' -fuzz '^FuzzSanitize$' -fuzztime=1m ./sanitizer`).
- CI runs the `-race` tests, with the stress tests five times over and every fuzz
  target.
