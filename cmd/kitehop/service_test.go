package main

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/kitehop-app/kitehop/internal/store"
)

type databaseError int

func (d databaseError) Code() int     { return int(d) }
func (d databaseError) Error() string { return "private SQL" }

func TestStorageProblem(t *testing.T) {
	for _, tc := range []struct {
		stage, cause    error
		operation, code string
	}{
		{store.ErrInitLock, syscall.Errno(5), "lock", "OS 5"},
		{store.ErrInitFile, syscall.Errno(112), "create", "OS 112"},
		{store.ErrKeyLookup, syscall.Errno(5), "read", "OS 5"},
		{store.ErrKeySave, syscall.Errno(5), "save", "OS 5"},
		{store.ErrInitSchema, databaseError(14), "initialize", "SQLite 14"},
		{store.ErrPublish, errors.New("private file"), "move", ""},
	} {
		err := fmt.Errorf("%w: private path: %w", tc.stage, tc.cause)
		got := storageProblem(err).Error()
		if !strings.Contains(got, tc.operation) || !strings.Contains(got, tc.code) || strings.Contains(got, "private") {
			t.Fatalf("%v: %q", tc.stage, got)
		}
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
