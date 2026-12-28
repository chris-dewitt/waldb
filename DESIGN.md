# Design decisions

## One durable representation

Each frame contains the following fields in order. All numbers are unsigned little-endian 32-bit integers.

| Field | Bytes | Meaning |
|---|---:|---|
| Magic | 4 | ASCII WDB1 |
| Length | 4 | SQL byte count N, 1 through 65536 |
| Header CRC | 4 | IEEE CRC32 over the first eight bytes |
| Body | N | Original CREATE or INSERT argument in UTF-8 |
| Body CRC | 4 | IEEE CRC32 over the body |

The separate header checksum catches a corrupted length before it can masquerade as a short body. Storing SQL simplifies inspection but ties recovery to this parser. Preserve WDB1 parsing when adding syntax.

Parse and validate constraints before appending one frame. Sync before publishing to the map. An I/O failure disables further statements on that handle. Reopen to determine the outcome. Sync relies on filesystem and hardware behavior. Directory creation is not synced. No power-loss testing.

## Replay

Read from offset zero, validate framing and both checksums, then execute without logging. Reject SELECT and semantic failures. A clean boundary ends replay. Assume EOF inside a plausible final frame is a torn append, truncate to the preceding boundary and sync before accepting new writes. Incomplete frames cannot always be distinguished from damage. CRC does not detect whole-record deletion, all reorderings or deliberate tampering. Back up suspect files before opening.

For B log bytes recovery costs expected O(B) time. Memory grows with row count and text bytes. In-process lookup and duplicate checks are expected O(1) after parsing. Parsing and encoding cost O(statement bytes), plus one sync for writes. Every CLI invocation pays replay cost.

## Next experiments

1. Add a rebuildable on-disk B+ tree mapping signed IDs to WAL offsets. Use fixed-size checksummed pages, sorted leaf entries and internal separator keys. Test leaf splits, propagated splits and root growth against the map.
2. Publish a copy-on-write root with a durable WAL checkpoint offset after syncing pages. Replay the suffix or rebuild from the log if the checkpoint is invalid.
3. Inject failures around sync and checkpoint publication, then compare restart costs across data sizes.
