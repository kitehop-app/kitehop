# Local storage

Each group uses a private directory and a SQLite database in WAL mode. Record payloads are encrypted and authenticated with a key kept in the credential store. The database is not encrypted as a whole.

Record IDs, signed headers, payload hashes, log positions, authors, timestamps, deletion state and deletion target IDs are plaintext metadata. In particular, `records.target_id` lets the store recognize an item that arrives after its deletion. Anyone with the database can see which record a deletion targets. Reads recover the target from the authenticated object, not the index.

Use a local directory outside cloud sync folders such as OneDrive. SQLite WAL relies on local locking and shared memory. On Windows the directory needs a protected DACL with full control for the current user, inherited by files and subdirectories. Only the current user, Administrators and SYSTEM may own the directory or files or have access entries.

A deletion clears the item payload and records a pending checkpoint in the same transaction. `ErrCleanupPending` means the deletion committed but older ciphertext may remain in the database or WAL. Retry `Cleanup` periodically, not the write. It does not wait for readers to release the WAL. `Open` tries once; unrelated writes do not retry. This does not erase backups or filesystem snapshots.
