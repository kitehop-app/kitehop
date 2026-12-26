package store

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const perProcess = 32

func TestStoreChild(t *testing.T) {
	role := os.Getenv("KITEHOP_STORE_TEST_ROLE")
	if role == "" {
		t.Skip("child process only")
	}
	barrier := func() {
		fmt.Println("ready")
		var token [1]byte
		if _, err := io.ReadFull(os.Stdin, token[:]); err != nil {
			t.Fatal(err)
		}
	}
	barrier()
	dir := os.Getenv("KITEHOP_STORE_TEST_DIR")
	s := openTest(t, dir, &testKeys{dir: os.Getenv("KITEHOP_STORE_TEST_KEYS")})
	ctx := t.Context()
	if role == "crash" {
		if _, err := s.db.Exec("PRAGMA cache_size = 8; PRAGMA wal_autocheckpoint = 0"); err != nil {
			t.Fatal(err)
		}
		a := item(1, "committed")
		save(t, s, a)
		walSize := func() int64 {
			info, err := os.Stat(filepath.Join(dir, databaseName+"-wal"))
			if err != nil {
				t.Fatal(err)
			}
			return info.Size()
		}
		before := walSize()
		err := s.write(ctx, func(b *batch) error {
			if err := b.put(ctx, deletion(1, a), true); err != nil {
				return err
			}
			if err := b.put(ctx, item(2, string(bytes.Repeat([]byte("pending"), 100000))), true); err != nil {
				return err
			}
			if walSize() <= before {
				t.Fatal("uncommitted pages did not spill to WAL")
			}
			barrier() // The parent kills this process before COMMIT.
			return errors.New("unexpected resume")
		})
		t.Fatal(err)
	}
	target := record([16]byte{3}, 1, 1, Item, []byte("concurrent fill"))
	save(t, s, absent(target))
	barrier()
	if role == "a" {
		save(t, s, target)
	} else if err := s.Save(ctx, deletion(1, target)); err != nil && !errors.Is(err, ErrCleanupPending) {
		// The other writer can win the lock after this deletion commits.
		t.Fatal(err)
	}
	// Deliberately share a log to exercise sequence allocation under contention.
	for i := range perProcess {
		_, err := s.Append(ctx, testLog, func(seq, ms int64) (Record, error) {
			return record(testLog, seq, ms, Item, fmt.Appendf(nil, "%s:%d", role, i)), nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

type child struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func startChild(t *testing.T, dir, keyDir, role string) *child {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestStoreChild$")
	cmd.Env = append(os.Environ(), "KITEHOP_STORE_TEST_DIR="+dir, "KITEHOP_STORE_TEST_KEYS="+keyDir, "KITEHOP_STORE_TEST_ROLE="+role)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	c := &child{cmd: cmd, in: in, out: bufio.NewReader(out)}
	c.ready(t)
	return c
}

func (c *child) ready(t *testing.T) {
	t.Helper()
	line, err := c.out.ReadString('\n')
	if err != nil || line != "ready\n" {
		rest, _ := io.ReadAll(c.out)
		t.Fatalf("child not ready: %s%s (%v)", line, rest, err)
	}
}

func (c *child) resume(t *testing.T) {
	t.Helper()
	if _, err := c.in.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentProcesses(t *testing.T) {
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	a := startChild(t, dir, keys.dir, "a")
	b := startChild(t, dir, keys.dir, "b")
	a.resume(t)
	b.resume(t)
	a.ready(t)
	b.ready(t)
	a.resume(t)
	b.resume(t)
	for _, c := range []*child{a, b} {
		output, err := io.ReadAll(c.out)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.cmd.Wait(); err != nil {
			t.Fatalf("child: %v: %s", err, output)
		}
	}
	if entries, err := os.ReadDir(keys.dir); err != nil || len(entries) != 1 {
		t.Fatalf("expected one storage key: %v, %v", entries, err)
	}
	s := openTest(t, dir, keys)
	checkCleanupID(t, s, nil)
	checkRecord(t, s, record([16]byte{3}, 1, 1, Item, []byte("concurrent fill")), Deleted)
	want := make(map[string]bool)
	for _, role := range []string{"a", "b"} {
		for i := range perProcess {
			want[fmt.Sprintf("%s:%d", role, i)] = true
		}
	}
	var seq, ms int64
	err := s.After(t.Context(), testLog, 0, func(r Record) error {
		seq++
		if r.Seq != seq || r.TimeMS <= ms || !want[string(r.Payload)] {
			t.Fatalf("unexpected record: %d %d %q", r.Seq, r.TimeMS, r.Payload)
		}
		ms = r.TimeMS
		delete(want, string(r.Payload))
		return nil
	})
	if err != nil || len(want) != 0 {
		t.Fatalf("missing %d records: %v", len(want), err)
	}
}

func TestCrashDuringWrite(t *testing.T) {
	dir, keys := filepath.Join(t.TempDir(), "data"), &testKeys{dir: t.TempDir()}
	c := startChild(t, dir, keys.dir, "crash")
	c.resume(t)
	c.ready(t)
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := c.cmd.Wait(); !errors.As(err, &exit) {
		t.Fatalf("expected killed child: %v", err)
	}
	s := openTest(t, dir, keys)
	var integrity string
	if err := s.db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check: %s, %v", integrity, err)
	}
	a := item(1, "committed")
	checkRecord(t, s, a, Present)
	if _, err := s.Get(t.Context(), deletion(1, a).ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("uncommitted deletion: %v", err)
	}
	logs, err := s.Logs(t.Context())
	if err != nil || len(logs) != 1 || len(logs[0].Positions) != 1 || logs[0].Positions[0].ID != a.ID {
		t.Fatalf("unexpected snapshot after crash: %v, %v", logs, err)
	}
	if _, err := s.Append(t.Context(), testLog, func(seq, ms int64) (Record, error) {
		if seq != 2 {
			t.Fatalf("next sequence: %d", seq)
		}
		return record(testLog, seq, ms, Item, []byte("after crash")), nil
	}); err != nil {
		t.Fatal(err)
	}
}
