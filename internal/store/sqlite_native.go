//go:build android || kitehop_native_sqlite

package store

import (
	"database/sql"
	"errors"
	"fmt"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// Use Android's C runtime for filesystem access. The extra build tag
// exercises the same driver with the full store test suite on the host.
const nativeDriver = "kitehop-sqlite3"

func init() {
	sql.Register(nativeDriver, &sqlite3.SQLiteDriver{
		ConnectHook: func(c *sqlite3.SQLiteConn) error {
			// Apply on each physical connection, including replacements.
			_, err := c.Exec("PRAGMA trusted_schema=OFF; PRAGMA temp_store=MEMORY; PRAGMA journal_size_limit=16777216", nil)
			return err
		},
	})
}

func connect(path string, timeoutMS int) (*sql.DB, error) {
	return sql.Open(nativeDriver, sqliteURL(path, "mode=rw&_txlock=immediate&_secure_delete=on&_synchronous=FULL"+
		fmt.Sprintf("&_busy_timeout=%d", timeoutMS)))
}

func connectArchive(path string) (*sql.DB, error) {
	return sql.Open(nativeDriver, sqliteURL(path, "mode=ro&immutable=1&_query_only=on&_busy_timeout=0"))
}

func sqliteBusy(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && (e.Code == sqlite3.ErrBusy || e.Code == sqlite3.ErrLocked)
}

func sqliteFull(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && e.Code == sqlite3.ErrFull
}
