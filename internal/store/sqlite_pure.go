//go:build !android && !kitehop_native_sqlite

package store

import (
	"database/sql"
	"errors"
	"fmt"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func connect(path string, timeoutMS int) (*sql.DB, error) {
	// Apply connection-local settings even when database/sql replaces a connection.
	return sql.Open("sqlite", sqliteURL(path, "mode=rw&_txlock=immediate"+
		fmt.Sprintf("&_pragma=busy_timeout(%d)", timeoutMS)+
		"&_pragma=secure_delete(ON)&_pragma=synchronous(FULL)"+
		"&_pragma=temp_store(MEMORY)&_pragma=trusted_schema(OFF)&_pragma=journal_size_limit(16777216)"))
}

func connectArchive(path string) (*sql.DB, error) {
	return sql.Open("sqlite", sqliteURL(path, "mode=ro&immutable=1&_pragma=temp_store(MEMORY)"+
		"&_pragma=query_only(1)&_pragma=trusted_schema(OFF)"))
}

func sqliteBusy(err error) bool {
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	code := e.Code() & 0xff // Include extended busy and locked codes.
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func sqliteFull(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_FULL
}
