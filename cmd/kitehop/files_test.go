package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
)

func TestParseFileCommands(t *testing.T) {
	for _, args := range [][]string{
		{"send-file"}, {"send-file", ""}, {"send-file", "one", "two"},
		{"fetch"}, {"fetch", "1234567"}, {"fetch", "1234567!"}, {"fetch", strings.Repeat("a", 65)},
		{"save", "abcdabcd"}, {"save", "abcdabcd", ""}, {"save", "abcdabcd", "one", "two"},
	} {
		if _, ok := parse(args); ok {
			t.Fatalf("accepted %q", args)
		}
	}
	for _, args := range [][]string{
		{"send-file", "my file"}, {"fetch", "1234abcd"}, {"save", strings.Repeat("A", 64), "new copy"},
		{"send-file", filepath.Join("dir\xff", "photo.jpg")}, {"save", "1234abcd", "dest\xff"},
	} {
		if _, ok := parse(args); !ok {
			t.Fatalf("rejected %q", args)
		}
	}
}

func TestFileIDAndDisplay(t *testing.T) {
	for _, id := range []string{"", strings.Repeat("x", 64), strings.Repeat("1", 63)} {
		st := api.Status{Attachments: true, Grouped: true, ID: id}
		if err := new(client).file(t.Context(), command{name: "send-file"}, st); err != problem("service") {
			t.Fatalf("invalid device ID: %v", err)
		}
	}
	files := []api.File{{ID: strings.Repeat("a", 64)}, {ID: "aaaaaaaa" + strings.Repeat("b", 56)}}
	if _, err := findFile(files, "aaaaaaaa"); err != problem("ambiguous") {
		t.Fatalf("duplicate prefix: %v", err)
	}
	if _, err := findFile(files, "bbbbbbbb"); err != problem("file_not_found") {
		t.Fatalf("unknown prefix: %v", err)
	}
	if f, err := findFile(files, "AAAAAAAAB"); err != nil || f.ID != files[1].ID {
		t.Fatalf("unique prefix: %v %v", f, err)
	}
	text := logText(&api.Message{File: "photo\x1b[2J\n.jpg", Text: "caption\u202e\r"})
	if strings.ContainsAny(text, "\x1b\n\u202e\r") || !strings.Contains(text, "photo") || !strings.Contains(text, "caption") {
		t.Fatalf("unsafe or incomplete log: %q", text)
	}
}

type fileTransport func(*http.Request) *http.Response

func (fn fileTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r), nil
}

func TestChangingUploadNeverDeliversFullLength(t *testing.T) {
	for _, change := range []string{"growth", "truncation", "modified"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sample")
			if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
			c := client{http: http.Client{Transport: fileTransport(func(r *http.Request) *http.Response {
				var first [1]byte
				if _, err := io.ReadFull(r.Body, first[:]); err != nil {
					t.Fatal(err)
				}
				var err error
				switch change {
				case "growth":
					err = os.Truncate(path, 5)
				case "truncation":
					err = os.Truncate(path, 2)
				case "modified":
					stamp := time.Unix(946684800, 0)
					err = os.Chtimes(path, stamp, stamp)
				}
				if err != nil {
					t.Fatal(err)
				}
				rest, err := io.ReadAll(r.Body)
				if err != problem("file_input") || int64(len(rest)+1) >= r.ContentLength {
					t.Fatalf("source change delivered %d/%d bytes: %v", len(rest)+1, r.ContentLength, err)
				}
				return &http.Response{StatusCode: 400, Body: http.NoBody}
			})}}
			if err := c.upload(t.Context(), path, strings.Repeat("a", 64)); err != problem("file_input") {
				t.Fatalf("wrong upload error: %v", err)
			}
		})
	}
}

func TestUploadReadFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s := &uploadSource{file: f, left: 4}
	if _, err := io.ReadAll(s); err != problem("file_input") || !s.failed.Load() {
		t.Fatalf("unexpected read error: %v", err)
	}
}

type lostUploadResponse struct{}

func (lostUploadResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, err
	}
	return nil, os.ErrDeadlineExceeded
}

func TestEmptyUploadAndUnconfirmedResponse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	c := client{http: http.Client{Transport: fileTransport(func(r *http.Request) *http.Response {
		if r.ContentLength != 0 || r.Body != http.NoBody {
			t.Fatal("empty file streamed as an unknown-length upload")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}
	})}}
	id := strings.Repeat("a", 64)
	if err := c.upload(t.Context(), path, id); err != problem("upload_unknown") {
		t.Fatalf("empty response: %v", err)
	}
	if err := c.upload(t.Context(), path+"\xff", id); err != problem("file_input") {
		t.Fatalf("invalid file name: %v", err)
	}
	c.http.Transport = lostUploadResponse{}
	if err := c.upload(t.Context(), path, id); err != problem("upload_unknown") || !strings.Contains(err.Error(), "kitehop log") {
		t.Fatalf("lost response: %v", err)
	}
}

type cancelRead struct{ cancel context.CancelFunc }

func (r cancelRead) Read([]byte) (int, error) { r.cancel(); return 0, context.Canceled }

func TestManualFetchAndInterruptedSave(t *testing.T) {
	st := api.Status{Attachments: true, Grouped: true, ID: strings.Repeat("a", 64)}
	size := uint64(100_000_001)
	file := api.File{ID: strings.Repeat("b", 64), Size: &size, State: "manual"}
	list := api.FileList{Device: st.ID, Files: []api.File{file}}
	fetched := false
	var failure error
	var duringRead context.CancelFunc
	c := client{http: http.Client{Transport: fileTransport(func(r *http.Request) *http.Response {
		resp := &http.Response{StatusCode: 200, Header: make(http.Header)}
		switch r.Method + " " + r.URL.Path {
		case "GET /files":
			data, err := json.Marshal(list)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body = io.NopCloser(bytes.NewReader(data))
		case "POST /files/" + file.ID + "/fetch":
			var input map[string]string
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["device"] != st.ID {
				t.Fatal("unbound file request")
			}
			fetched = true
			resp.Body = io.NopCloser(strings.NewReader("{}"))
		case "GET /files/" + file.ID + "/content":
			if r.URL.Query().Get("device") != st.ID {
				t.Fatal("unbound export")
			}
			resp.Header.Set("Content-Type", "application/octet-stream")
			resp.ContentLength = int64(size)
			resp.Body = io.NopCloser(strings.NewReader("interrupted"))
			if failure != nil {
				resp.Body = io.NopCloser(iotest.ErrReader(failure))
			} else if duringRead != nil {
				resp.Body = io.NopCloser(io.MultiReader(strings.NewReader("first bytes"), cancelRead{duringRead}))
			}
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		return resp
	})}}
	dir := t.TempDir()
	save := command{name: "save", arg: short(file.ID), path: filepath.Join(dir, "new.bin")}
	if err := c.file(t.Context(), save, st); err != problem("unavailable") {
		t.Fatalf("saved partial file: %v", err)
	}
	local := save
	local.dissolved = true
	if err := c.file(t.Context(), local, st); err != problem("local_file_missing") || strings.Contains(err.Error(), "fetch") || fetched {
		t.Fatalf("offered a download for a dissolved chat: %v", err)
	}
	if err := c.file(t.Context(), command{name: "fetch", arg: short(file.ID)}, st); err != nil || !fetched {
		t.Fatalf("fetch: %v", err)
	}
	list.Files[0].Complete = true
	if err := c.file(t.Context(), save, st); err != problem("output") {
		t.Fatalf("truncated response: %v", err)
	}
	diskFull := syscall.ENOSPC
	if runtime.GOOS == "windows" {
		diskFull = syscall.Errno(112) // ERROR_DISK_FULL
	}
	failure = &os.PathError{Op: "write", Path: save.path, Err: diskFull}
	if err := c.file(t.Context(), save, st); err != problem("file_space") {
		t.Fatalf("full destination: %v", err)
	}
	failure = nil
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	duringRead = cancel
	if err := c.file(ctx, save, st); err != context.Canceled || ctx.Err() != context.Canceled {
		t.Fatalf("canceled export: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("leaked output: %v %v", entries, err)
	}
	list.Device = strings.Repeat("c", 64)
	if err := c.file(t.Context(), save, st); err != problem("file_expired") {
		t.Fatalf("accepted replacement identity: %v", err)
	}
}

func testFileCommands(t *testing.T, sender, receiver computer) {
	t.Helper()
	dir := t.TempDir()
	if _, err := sender.exec("", "send-file", dir); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("directory input: %v", err)
	}
	before := receiver.call(t, "", "copy")
	for name, data := range map[string][]byte{"空 + #.txt": {}, "photo & copy.bin": {0, 1, 27, 255, 0}} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		sender.call(t, "", "send-file", path)
		var id string
		eventually(t, "file message", func() bool {
			line, err := receiver.exec("", "log", "-n", "1")
			if err != nil || !strings.Contains(line, "[File] "+name) {
				return false
			}
			id = strings.ToUpper(strings.Fields(line)[0])
			return true
		})
		receiver.call(t, "", "fetch", id)
		target := filepath.Join(dir, "copy-"+name)
		eventually(t, "export", func() bool {
			_, err := receiver.exec("", "save", id, target)
			if err != nil && !strings.Contains(err.Error(), "File not ready") {
				t.Fatal(err)
			}
			return err == nil
		})
		if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("export: %v %v", got, err)
		}
		if err := os.WriteFile(target, []byte("keep me"), 0600); err != nil {
			t.Fatal(err)
		}
		zhReceiver := receiver
		zhReceiver.env = append(zhReceiver.env, "LC_ALL=zh_CN.UTF-8")
		if log := zhReceiver.call(t, "", "log", "-n", "1"); !strings.Contains(log, "[文件] "+name) {
			t.Fatal(log)
		}
		if _, err := zhReceiver.exec("", "save", id, target); err == nil || !strings.Contains(err.Error(), "目标已存在") {
			t.Fatalf("overwrite: %v", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "keep me" {
			t.Fatalf("changed existing file: %s %v", got, err)
		}
	}
	if receiver.call(t, "", "copy") != before {
		t.Fatal("file replaced latest text")
	}
}
