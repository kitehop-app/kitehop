# Local storage

Each group uses a private directory and a SQLite database in WAL mode. Record payloads are encrypted and authenticated with a key kept in the credential store. The database is not encrypted as a whole.

Record IDs, signed headers, payload hashes, log positions, authors, timestamps, deletion state and deletion target IDs are plaintext metadata. In particular, `records.target_id` lets the store recognize an item that arrives after its deletion. Anyone with the database can see which record a deletion targets. Reads recover the target from the authenticated object, not the index.

A deletion clears the item payload and records a pending checkpoint in the same transaction. `ErrCleanupPending` means the deletion committed but older ciphertext may remain in the database or WAL. Retry `Cleanup`, not the write. Opening the store and subsequent writes also retry pending cleanup. This does not erase backups or filesystem snapshots.
