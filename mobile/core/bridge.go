package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/record"
)

func key(s string, length int) bool {
	return len(s) == length && strings.Trim(s, "0123456789abcdef") == ""
}

// Only finite, scoped JSON endpoints may enter the native bridge. There is
// no HTTP listener, global chat selection, or filesystem path in the API.
func permitted(method, path string) bool {
	if path == "/chats" {
		return method == "GET" || method == "POST"
	}
	rest, ok := strings.CutPrefix(path, "/chats/")
	chat, route, found := strings.Cut(rest, "/")
	if !ok || !found || !key(chat, 32) {
		return false
	}
	switch method + " " + route {
	case "GET status", "GET history", "GET files", "GET preferences", "POST preferences", "POST messages", "POST name", "POST alias", "GET restore", "POST restore", "POST invite", "POST leave", "POST dissolve":
		return true
	}
	resource, tail, _ := strings.Cut(route, "/")
	if method == "DELETE" && (resource == "messages" || resource == "devices") {
		return key(tail, 64)
	}
	id, op, _ := strings.Cut(tail, "/")
	return method == "POST" && resource == "files" && key(id, 64) && (op == "fetch" || op == "clear")
}

type response struct {
	header  http.Header
	status  int
	dst     io.Writer
	written int64
	err     error
}

func (r *response) Header() http.Header { return r.header }
func (r *response) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *response) Write(data []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	n, err := r.dst.Write(data)
	r.written += int64(n)
	if err != nil {
		r.err = err
	}
	return n, err
}
func (r *response) Flush() {}

func (d *Device) invoke(ctx context.Context, method, path, mime string, body io.Reader, out io.Writer) (*response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return nil, errInput
	}
	req.Header.Set("Content-Type", mime)
	w := &response{header: make(http.Header), dst: out}
	d.server.ServeHTTP(w, req)
	if w.err != nil {
		return nil, errStorage
	}
	if d.closed() {
		return nil, errClosed
	}
	return w, nil
}

func (d *Device) json(ctx context.Context, method, path, mime string, body io.Reader) (string, error) {
	var b bytes.Buffer
	w, err := d.invoke(ctx, method, path, mime, body, &b)
	if err != nil {
		return "", err
	}
	if w.status != 200 {
		var result api.Result
		if json.Unmarshal(b.Bytes(), &result) == nil && result.Error != "" {
			return "", errors.New(result.Error)
		}
		return "", errUnavailable
	}
	return b.String(), nil
}

// Request shares the desktop directory and chat API without a network hop.
func (d *Device) Request(method, path, body string) (string, error) {
	if !d.begin() {
		return "", errClosed
	}
	defer d.ops.Done()
	if len(path) > 9000 || len(body) > 6*record.MaxTextSize+4096 || !utf8.ValidString(body) || method != "POST" && body != "" {
		return "", errInput
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.EscapedPath() != u.Path || !permitted(method, u.Path) || u.RawQuery != "" && !(method == "GET" && strings.HasSuffix(u.Path, "/history")) {
		return "", errInput
	}
	if strings.HasSuffix(u.Path, "/restore") && path != "/chats/"+d.server.PrimaryID()+"/restore" {
		return "", errInput
	}
	if path == "/chats" && method == "GET" {
		list, code := d.server.Directory(d.ctx, true)
		if code != "" {
			return "", errors.New(code)
		}
		b, err := json.Marshal(list)
		if err != nil || d.closed() {
			return "", errClosed
		}
		return string(b), nil
	}
	return d.json(d.ctx, method, path, "application/json", strings.NewReader(body))
}

func (d *Device) scope(chat string) (string, error) {
	if !key(chat, 32) {
		return "", errInput
	}
	data, err := d.json(d.ctx, "GET", "/chats/"+chat+"/status", "application/json", nil)
	if err != nil {
		return "", err
	}
	var status api.Status
	if json.Unmarshal([]byte(data), &status) != nil || !key(status.ID, 64) || status.Removed || !status.Grouped {
		return "", errUnavailable
	}
	return status.ID, nil
}

// SendFile streams the native picker's local copy. The signed attachment
// uses only the chosen display name, never the local filesystem path.
func (d *Device) SendFile(chatID, path, name, caption string) (string, error) {
	if !d.begin() {
		return "", errClosed
	}
	defer d.ops.Done()
	if !filepath.IsAbs(path) || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return "", errInput
	}
	device, err := d.scope(chatID)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errInput
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errStorage
	}
	defer f.Close()
	q := url.Values{"device": {device}, "name": {name}, "caption": {caption}}
	result, err := d.json(d.ctx, "POST", "/chats/"+chatID+"/files?"+q.Encode(), "application/octet-stream", f)
	if err != nil {
		return "", err
	}
	var sent api.Result
	if json.Unmarshal([]byte(result), &sent) != nil || !key(sent.ID, 64) {
		return "", errStorage
	}
	return sent.ID, nil
}

// ExportFile requires an unused temporary file path controlled by the
// native picker. Never leave a partial export available for sharing.
func (d *Device) ExportFile(chatID, messageID, destinationPath string) error {
	if !d.begin() {
		return errClosed
	}
	defer d.ops.Done()
	if !filepath.IsAbs(destinationPath) || !key(messageID, 64) {
		return errInput
	}
	device, err := d.scope(chatID)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(destinationPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errStorage
	}
	w, err := d.invoke(d.ctx, "GET", "/chats/"+chatID+"/files/"+messageID+"/content?device="+device, "application/json", nil, f)
	closeErr := f.Close()
	if err == nil && closeErr == nil && w.status == 200 && w.header.Get("Content-Type") == "application/octet-stream" && strconv.FormatInt(w.written, 10) == w.header.Get("Content-Length") {
		return nil
	}
	_ = os.Remove(destinationPath)
	if err != nil {
		return err
	}
	return errUnavailable
}
