# waldb

[Technical specification and code walkthrough](TECHNICAL_SPEC.md)

A one-table database for exploring the cost of durable inserts and rebuilding an index. Each invocation opens a file, replays it, executes one statement and exits. Uses only Go's standard library.

## Setup and verification

Use Go 1.27.5 and a writable local disk. Commands use PowerShell from this repository. The binary name below targets Windows. Leave CGO disabled for these pure Go builds.

~~~powershell
$env:CGO_ENABLED = '0'
go mod download
go build .
go test -count=1 -timeout 90s ./...
go vet ./...
gofmt -l .
go test -run '^$' -bench . -benchmem -benchtime=100x
~~~

## Try a fresh file

~~~powershell
.\waldb.exe demo.wal "CREATE TABLE kv (id INTEGER PRIMARY KEY, value TEXT)"
.\waldb.exe demo.wal "INSERT INTO kv VALUES (7, 'O''Brien')"
.\waldb.exe demo.wal "SELECT value FROM kv WHERE id = 7;"
~~~

The first two return OK. The last prints O'Brien after reopening the file. Repeating the insert should fail. Errors go to stderr with exit code 1. Opening a missing file creates it even for a query.

These examples define the entire grammar. Only the integer and quoted string can change. Keywords and names are case insensitive. Use spaces between words, optional spaces around punctuation, optional trailing semicolon, signed 64-bit decimal IDs (optional minus, no plus), and single-quoted UTF-8 text with doubled apostrophes. Empty text is valid. No embedded CR/LF. Limit the whole argument to 65,536 bytes or the shell limit if lower. Missing keys are errors. No scans, joins, updates or arbitrary schemas.

## Storage and scope

The WAL is the only persistent copy. A Go map holds every row. Use one process at a time per file. No concurrency control, transactions, compaction or production-grade crash guarantees. A successful mutation has passed file Sync. A failed write may still replay. See [design](DESIGN.md) for recovery assumptions.

TestRestart checks constraints and reopening. TestTornTail cuts the last frame at every byte boundary and verifies subsequent appends. TestCorruption flips a bit in each byte of a complete frame. BenchmarkSelect includes parsing and lookup on an open one-row table. BenchmarkReplay opens, rebuilds and closes a two-record file. Neither measures sustained write throughput.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
