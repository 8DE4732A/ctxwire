# MVP wire format

Run matching builds at both ends. This experimental format has no version
negotiation. The tunnel carries POST with the same request target and
application headers. Its body is binary regardless of application content
type or encoding. Use a transparent private byte tunnel. Never put a content
transformer or automatic retry layer between these endpoints.

All integers are unsigned big endian. The 37-byte prefix contains a four-byte
original length, SHA-256 of the complete original and a one-byte mode.
Mode 0 carries Zstd-compressed original bytes (empty payload for empty body).
Mode 1 carries a Zstd-compressed sequence of ordered records. Each is a
32-byte SHA-256 followed by four-byte literal length and that many bytes.
Zero length references the receiver's cache. New chunks share a compression
stream. The sender compares actual sizes against full compression.

Chunking resets a 64-bit gear hash per cut. Skip 4 KiB, then shift left
and add the deterministic table entry for each byte. Require 15 zero low
bits before 16 KiB and 13 thereafter. Force a cut at 64 KiB or EOF.
The receiver bounds frame length to 16 MiB plus 256 KiB, decoder window to
8 MiB, and records to 4096. It verifies literal and cached hashes, length,
end of stream and full digest before dispatch. It re-chunks verified bytes
for its own store. Temporary files and rename protect readers from partial
writes. Disk failure can prevent acknowledgment without blocking forwarding.

Only B can set Ctxwire-Result on the tunnel response. A remembers hashes
after stored, clears its bounded hint map periodically by size and starts
cold on restart. B rebuilds its index from local files. Evictions, corruption
and small caches can immediately invalidate hints. HTTP 409 with result miss
is generated before any gateway request. Only that pair on a delta permits
one retry with the entire compressed body. All gateway result markers are
stripped. A fresh HTTP/1 connection per dispatch avoids pooled connection
replays. Ambiguous errors propagate as 502 or interrupted streams. There
is no distributed exactly-once guarantee across independent caller attempts.
