# Record and pairing vectors

Read these files as UTF-8 JSON. Binary fields are lowercase hex, `time_ms`, `now_ms` and `seq` are signed decimal strings, and codes are six ASCII digits. Do not normalize strings. All private keys here are public test inputs, never device credentials.

- `keys.json`: `private` is a 32-byte big-endian scalar. Derive the DER `spki` and `device_id`. The two certificates have the same SPKI; only extract their public keys, not their validity or trust. Reject each `invalid_private` and `invalid_spki` value.
- `records.json`: decode `wire` into bytes. If `fill` is present, **insert** `count` copies of the unsigned `byte` at the zero-based byte `offset` before parsing. Lengths, hashes and signatures are for the expanded input. Parse as a single binary `Record`, not a packet or a length-delimited stream. Use the top-level `group_id` and `author_spki` for every case.
- `pairing.json`: `prefixes` and exporter labels are literal ASCII. The exporter context is empty. Use `exporter` as fixed handshake output, independently for the pairing and group-proof computations. `group_proof` uses the old device ID. Check `ctx`, `transcript`, `commitment`, `digest` and `code`. `matches_baseline` says whether the first case's commitment verifies for this case. `short_codes` tests conversion of standalone 32-byte digests.
- `clock.json`: `advances` indicates eligibility to advance the local clock, not record validity.

Record results:

| `result` | Expected outcome |
|---|---|
| `ok` | Accept; compare the decoded fields, presence, `record_id`, `payload_hash` and `sign_digest`. |
| `limit` | Reject for exceeding a byte budget. |
| `invalid` | Reject during parsing, including malformed DER or signature integers outside `1 ≤ r,s < n` (P-256 order). |
| `signature` | Parsing succeeds; reject on author binding or signature verification. |

For `ok`, round-trip the original header, signature and optional payload byte-for-byte, dropping any unknown **outer** fields. The entire envelope need not be byte-identical. A missing payload still has a signed `payload_hash`. `create` gives the input body for a fresh record with the indicated header fields and the first test key. Compare decoded values after allowing for the fresh nonce, dependent hashes, and randomized signature. Always verify the provided signatures over the supplied bytes, not a re-encoding. The fixed signatures were generated with OpenSSL, independently of the Go encoder.
