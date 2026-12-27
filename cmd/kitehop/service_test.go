package main

import (
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/kitehop-app/kitehop/internal/store"
)

type backendError int

func (d backendError) Code() int     { return int(d) }
func (d backendError) Error() string { return "private backend" }

func TestStorageProblem(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, sqlErr := db.Exec("SELECT * FROM private_missing_table")
	if sqlErr == nil {
		t.Fatal("expected missing table")
	}
	for _, tc := range []struct {
		stage, cause    error
		operation, code string
	}{
		{store.ErrInitLock, syscall.Errno(5), "lock", "OS 5"},
		{store.ErrInitFile, syscall.Errno(112), "create", "OS 112"},
		{store.ErrKeyLookup, syscall.Errno(5), "read", "OS 5"},
		{store.ErrKeySave, syscall.Errno(5), "save", "OS 5"},
		{store.ErrKeyLookup, backendError(14), "read", ""},
		{store.ErrInitSchema, sqlErr, "initialize", "SQLite 1"},
		{store.ErrPublish, errors.New("private file"), "move", ""},
	} {
		err := fmt.Errorf("%w: private path: %w", tc.stage, tc.cause)
		got := storageProblem(err).Error()
		if !strings.Contains(got, tc.operation) || strings.Contains(got, "private") ||
			tc.code == "" && strings.Contains(got, "(") ||
			tc.code != "" && !strings.HasSuffix(got, "("+tc.code+")") {
			t.Fatalf("%v: %q", tc.stage, got)
		}
	}
	if got := storageProblem(errors.New("private detail")).Error(); got != problem("storage").Error() {
		t.Fatal(got)
	}
}

func TestCredentialSessionUnavailable(t *testing.T) {
	for _, stage := range []error{store.ErrKeyLookup, store.ErrKeySave} {
		err := fmt.Errorf("%w: %w", stage, syscall.Errno(1312))
		got := storageProblem(err).Error()
		if !strings.Contains(got, "OS 1312") || strings.Contains(got, "Windows desktop") != (runtime.GOOS == "windows") {
			t.Fatal(got)
		}
	}
}
