package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/store"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

func (c *client) file(ctx context.Context, cmd command, st api.Status) error {
	if !st.Attachments {
		return problem("version")
	}
	if !st.Grouped {
		return problem("ungrouped")
	}
	if st.Removed {
		return removedHint(st)
	}
	if !fullID(st.ID) {
		return problem("service")
	}
	if cmd.name == "send-file" {
		if err := c.upload(ctx, cmd.arg, st.ID); err != nil {
			return err
		}
		notice(tr("File sent.", "文件已发送。"))
		if st.Offline {
			hint()
		}
		return nil
	}

	var list api.FileList
	if err := c.json(ctx, "GET", "/files", nil, &list); err != nil {
		return err
	}
	if list.Device != st.ID {
		return problem("file_expired")
	}
	f, err := findFile(list.Files, cmd.arg)
	if err != nil {
		return err
	}
	if cmd.name == "fetch" {
		if !f.Complete {
			if err := c.action(ctx, "POST", "/files/"+f.ID+"/fetch", map[string]string{"device": st.ID}); err != nil {
				return err
			}
			notice(fmt.Sprintf(tr("Download requested. Once ready, run %s ID PATH.", "已请求下载。下载完成后，运行 %s 编号 路径。"), c.invocation("save")))
		} else {
			notice(fmt.Sprintf(tr("Already downloaded. Run %s ID PATH.", "已下载。运行 %s 编号 路径 另存为文件。"), c.invocation("save")))
		}
		return nil
	}
	if !f.Complete || f.Size == nil {
		if cmd.dissolved {
			return problem("local_file_missing")
		}
		return problem("unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost/files/"+f.ID+"/content?device="+url.QueryEscape(st.ID), nil)
	if err != nil {
		return problem("service")
	}
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if *f.Size > manifest.MaxSize || resp.ContentLength != int64(*f.Size) || resp.Header.Get("Content-Type") != "application/octet-stream" {
		return problem("service")
	}
	if err := transfer.Save(ctx, cmd.path, resp.Body, resp.ContentLength); err != nil {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, os.ErrExist):
			return problem("file_exists")
		case store.IsSpaceError(err):
			return problem("file_space")
		}
		return problem("output")
	}
	notice(tr("File saved.", "文件已保存。"))
	return nil
}

func fullID(id string) bool {
	return len(id) == 64 && strings.Trim(id, "0123456789abcdef") == ""
}

func findFile(files []api.File, prefix string) (api.File, error) {
	prefix = strings.ToLower(prefix)
	var match api.File
	for _, f := range files {
		if strings.HasPrefix(f.ID, prefix) {
			if match.ID != "" {
				return api.File{}, problem("ambiguous")
			}
			match = f
		}
	}
	if match.ID == "" {
		return api.File{}, problem("file_not_found")
	}
	if !fullID(match.ID) {
		return api.File{}, problem("service")
	}
	return match, nil
}

type uploadSource struct {
	file    *os.File
	initial os.FileInfo
	left    int64
	failed  atomic.Bool // the transport may read while an early response arrives
}

func (s *uploadSource) Read(p []byte) (int, error) {
	if s.failed.Load() {
		return 0, problem("file_input")
	}
	if s.left == 0 {
		return 0, io.EOF
	}
	n, err := s.file.Read(p[:min(int64(len(p)), s.left)])
	// The service can commit as soon as Content-Length bytes arrive.
	// Withhold the last read until we have checked the open file again.
	if err == nil && int64(n) == s.left {
		info, statErr := s.file.Stat()
		if statErr != nil || info.Size() != s.initial.Size() || !info.ModTime().Equal(s.initial.ModTime()) {
			err = problem("file_input")
		}
	}
	if err != nil {
		s.failed.Store(true)
		return 0, problem("file_input")
	}
	s.left -= int64(n)
	return n, nil
}

func (c *client) upload(ctx context.Context, path, device string) error {
	name := filepath.Base(path)
	if !utf8.ValidString(name) {
		return problem("file_input")
	}
	// Check the path first so opening a named pipe cannot hang the client.
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return problem("file_input")
	}
	f, err := os.Open(path)
	if err != nil {
		return problem("file_input")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) > manifest.MaxSize {
		return problem("file_input")
	}
	q := url.Values{"device": {device}, "name": {name}}
	src := &uploadSource{file: f, initial: info, left: info.Size()}
	var body io.Reader = src
	if info.Size() == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/files?"+q.Encode(), body)
	if err != nil {
		return problem("input")
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.do(req)
	if resp != nil {
		defer resp.Body.Close()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if src.failed.Load() {
		return problem("file_input")
	}
	if err != nil {
		var network *url.Error
		if errors.As(err, &network) {
			return problem("upload_unknown")
		}
		return err
	}
	var out api.Result
	if json.NewDecoder(resp.Body).Decode(&out) != nil || !fullID(out.ID) {
		return problem("upload_unknown")
	}
	return nil
}
