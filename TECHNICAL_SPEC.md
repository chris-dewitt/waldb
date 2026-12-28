# waldb | Technical specification

**How I recover a table from a sequence of writes**

My starting question was simple. If the process disappears halfway through an insert, what can the next process safely read? I kept the database small enough to answer that question down to the byte. The only durable representation is a file of checksummed statements. The table is a Go map that I can throw away and reconstruct.

| Decision | Consequence |
|---|---|
| One table, one signed 64-bit key, one UTF-8 value | I can isolate recovery and uniqueness from schema management. |
| One process at a time, one statement per invocation | Every command exercises startup. The caller must prevent concurrent access. |
| Append a complete frame, then sync, then update memory | I pay one file sync for each accepted mutation. |
| Keep the full value in the index | Point reads need no second file access after replay. All live data must fit in RAM. |
| Log the original SQL argument | I can inspect a record with a hex viewer. Parser compatibility becomes part of the file format. |

[Run the examples](README.md) · [Storage design](DESIGN.md) · [Implementation](main.go) · [Tests](main_test.go)

## 1. Follow an insert from the shell

I use this example because it exercises a negative key, an embedded quote, and a restart between every statement. From PowerShell in the repository root, with Go 1.27.5 available, I use a unique file in the temporary directory.

~~~powershell
go build .
$db = Join-Path $env:TEMP ("waldb-" + (New-Guid) + ".wal")
.\waldb.exe $db "CREATE TABLE kv (id INTEGER PRIMARY KEY, value TEXT)"
.\waldb.exe $db "INSERT INTO kv VALUES (-2, 'O''Brien')"
.\waldb.exe $db "SELECT value FROM kv WHERE id=-2;"
Format-Hex -Path $db
~~~

The query prints `O'Brien`. The two mutations leave 122 bytes. The query contributes zero bytes. Opening even a missing file for a query creates it, so a failed lookup can leave an empty file behind.

~~~text
main → run → openDB → recover → execute(record, true) for each valid record
           → execute(argument, false) → close → print
~~~

In `run` I require exactly two arguments after the executable name. I open the file before evaluating the new statement because the previous records determine whether the table and key exist. I check the execution and close errors before printing the result. `main` turns a returned error into a message on stderr and exit status 1.

## 2. From text to a typed operation

I chose three anchored regular expressions because the grammar has exactly three shapes. There is no nesting, expression precedence, or variable table name. Each pattern must consume the entire normalized argument, so appending another statement fails. If I add compound predicates, I would introduce a tokenizer and explicit grammar before extending these patterns.

[main.go, lines 33–41](main.go#L33-L41)

~~~go
func parse(s string) (statement, error) {
	if len(s) > limit || !utf8.ValidString(s) {
		return statement{}, errors.New("expected UTF-8 statement up to 65536 bytes")
	}
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), ";"))
	if create.MatchString(s) {
		return statement{op: "create"}, nil
	}
	m := insert.FindStringSubmatch(s)
~~~

The outer trim lets me accept whitespace around an optional final semicolon. The size check runs first, so the limit includes that whitespace and uses bytes. Inside the grammar I use ordinary spaces between words. The quoted text may be empty. A doubled apostrophe becomes one apostrophe after matching. `strconv.ParseInt` parses base ten with a 64-bit signed range, so overflow fails before a write.

I represent “no table” with a nil map and “empty table” with a newly allocated map. The two-result map lookup also distinguishes a missing key from a key whose value is the empty string. I check these conditions in `execute` on both paths.

| Operation | Required state | Effect |
|---|---|---|
| CREATE | Map is nil | Allocate an empty map |
| INSERT | Map exists and key is absent | Add exactly one pair |
| SELECT | Map exists, key is present, normal execution | Return the stored text immediately |

A duplicate INSERT in the log is an invalid history. I fail recovery even if its checksum is correct. Replaying a SELECT also fails because the writer never logs reads.

## 3. The bytes I write

[main.go, lines 59–66](main.go#L59-L66)

~~~go
func frame(s string) []byte {
	b := make([]byte, 12+len(s))
	copy(b, "WDB1")
	le.PutUint32(b[4:], uint32(len(s)))
	le.PutUint32(b[8:], crc32.ChecksumIEEE(b[:8]))
	copy(b[12:], s)
	return le.AppendUint32(b, crc32.ChecksumIEEE([]byte(s)))
}
~~~

I use a fixed 12-byte header so I can validate the size before allocating storage for the body. All integers in the frame are unsigned 32-bit little-endian. The key itself stays in decimal text.

| Offset from frame start | Bytes | Interpretation |
|---|---:|---|
| 0 | 4 | ASCII magic and format version `WDB1` |
| 4 | 4 | N, the original argument length in bytes, 1 through 65,536 |
| 8 | 4 | IEEE CRC32 of the first eight bytes |
| 12 | N | Original statement, including any optional semicolon |
| 12 + N | 4 | IEEE CRC32 of the statement alone |

In the example, CREATE has 52 bytes of text and occupies offsets 0 through 67. INSERT has 38 bytes of text. Its header starts at 68, its text starts at 80, and its checksum occupies 118 through 121. If the file ends at length 120, only two bytes of the final checksum exist. Recovery keeps the first 68 bytes. If all 122 bytes exist and that checksum is wrong, recovery fails and preserves the file for inspection.

The header checksum matters here. A damaged length could otherwise turn a complete but corrupt record into an apparent short read, which would trigger truncation. CRC32 detects many accidental changes. It cannot establish authenticity, detect every possible change, or prove that a whole record was never removed.

## 4. Where I put the durability boundary

[main.go, lines 160–178](main.go#L160-L178)

~~~go
if !replay {
	if _, e = d.file.Seek(0, io.SeekEnd); e != nil {
		d.failed = true
		return "", e
	}
	if _, e = d.file.Write(frame(s)); e == nil {
		e = d.file.Sync()
	}
	if e != nil {
		d.failed = true
		return "", e
	}
}
if st.op == "create" {
	d.rows = make(map[int64]string)
} else {
	d.rows[st.key] = st.value
}
return "OK", nil
~~~

The placement of the map update is the critical detail. Both normal execution and replay reach it, but only a new mutation enters the file-writing branch. I can use one implementation of the logical state transition without appending another copy during recovery.

I open with read/write and create flags. An append-only handle prevented truncation during the Windows torn-tail test. Seeking to the end on a writable handle lets me repair a short tail and continue appending. There is a race between seek and write if two processes open the same file. I provide no locking, so exclusive access is a precondition.

| Failure point | What I can infer on the next open |
|---|---|
| Validation fails | No new frame was attempted. Startup may already have repaired an older tail. |
| Seek, write or sync fails | The handle is marked failed. A complete surviving frame may replay even though the caller saw an error. |
| Sync succeeds but the process exits before printing | A restart can recover the insert. Retrying may return a duplicate-key error. |
| Output is successful | The mutation passed file sync and close. The OS and device still have to honor their storage guarantees. |

I do not sync the parent directory on file creation. This implementation has no multi-statement transactions, undo log, or tested power-loss guarantee.

## 5. Recovery is a scan with a safe offset

I track `off` as the number of bytes already validated and applied. I advance it by `16 + N` only after the statement succeeds. `io.ReadFull` lets me distinguish a boundary between records from a partially filled buffer.

[main.go, lines 104–122](main.go#L104-L122)

~~~go
size := le.Uint32(h[4:])
if string(h[:4]) != "WDB1" || size == 0 || size > limit || le.Uint32(h[8:]) != crc32.ChecksumIEEE(h[:8]) {
	return fmt.Errorf("bad header at %d", off)
}
b := make([]byte, size+4)
_, e = io.ReadFull(d.file, b)
if e == io.EOF || e == io.ErrUnexpectedEOF {
	break
}
if e != nil {
	return e
}
if le.Uint32(b[size:]) != crc32.ChecksumIEEE(b[:size]) {
	return fmt.Errorf("bad checksum at %d", off)
}
if _, e = d.execute(string(b[:size]), true); e != nil {
	return fmt.Errorf("invalid WAL at %d: %w", off, e)
}
off += int64(16 + size)
~~~

| What the scan sees | Decision |
|---|---|
| EOF before a new header begins | Return success without changing the file |
| 1–11 header bytes | Check the available magic prefix. With at least eight bytes, check the full length and available header CRC prefix. Reject disagreement. Otherwise treat the suffix as incomplete. |
| Full header with invalid magic, size or checksum | Stop with its byte offset |
| Valid header, short body or short body checksum at EOF | Treat the record as incomplete |
| Full record with invalid body checksum or invalid operation | Stop with its byte offset |
| Other I/O error | Return the error |

For an incomplete suffix I truncate at `off` and sync. The repair is automatic and changes the file. If I suspect disk damage, I preserve a separate copy before opening it. An incomplete body could be a torn append or lost bytes from a previously acknowledged record. The available bytes cannot distinguish those cases.

## 6. What I check and what it costs

[main_test.go, lines 48–55](main_test.go#L48-L55)

~~~go
func TestTornTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	for i := range len(frame(put)) {
		check(t, os.WriteFile(p, append(frame(schema), frame(put)[:i]...), 0600))
		check(t, run([]string{p, put}))
		check(t, run([]string{p, get}))
	}
}
~~~

The loop writes every proper prefix of the final 54-byte frame after a known-good CREATE. Each iteration then inserts the same key and opens the file again to query it. That second open checks the next append landed on a valid boundary. `TestCorruption` flips the low bit at each byte position in a complete CREATE frame. `TestRestart` checks the actual decoded value and invalid operations. `TestSyntax` checks unsupported input, overflow and statement chaining.

~~~powershell
go test -count=1 -v ./...
go vet ./...
go test -run '^$' -bench . -benchmem -benchtime=100x
~~~

For B bytes of history, recovery takes expected O(B) time. An open-table lookup takes expected O(1) map work plus parsing and output. Encoding is linear in statement length, followed by storage latency. Memory grows with the number of keys and retained text. `BenchmarkSelect` times parsing and a map lookup on one row. `BenchmarkReplay` opens and closes a two-record file. A real CLI lookup pays replay every time.

The next cost I would measure is startup as B grows. My first disk index would be a rebuildable B+ tree keyed by signed ID with WAL offsets in its leaves. I would test splits against the existing map, then add a durable root and replay offset. Publishing the root before its pages reach disk would introduce a new recovery failure, so I would test interrupted publication before trusting the checkpoint.
