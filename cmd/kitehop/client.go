package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
)

type client struct {
	dir      string
	chat     string // resolved local ID for this command, never a name or a prefix
	http     http.Client
	hasChats bool
	explicit bool // include the selector in command suggestions
}

func local(dir string) *client {
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket(dir))
	}, ResponseHeaderTimeout: 20 * time.Second}
	return &client{dir: dir, http: http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *client) request(ctx context.Context, method, path string, in any) (io.ReadCloser, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, problem("input")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return nil, problem("input")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *client) do(req *http.Request) (*http.Response, error) {
	// Route streams, upload bodies and attachment downloads through the
	// same selected service as ordinary JSON requests.
	if c.chat != "" {
		req.URL.Path = "/chats/" + c.chat + req.URL.Path
		req.URL.RawPath = ""
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var out api.Result
		if json.NewDecoder(resp.Body).Decode(&out) != nil {
			return nil, problem("service")
		}
		return nil, problem(out.Error)
	}
	if req.Method == "GET" && req.URL.Path == "/status" {
		c.hasChats = resp.Header.Get("KiteHop-Chats") == "1"
	}
	return resp, nil
}

func (c *client) json(ctx context.Context, method, path string, in, to any) error {
	body, err := c.request(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer body.Close()
	if json.NewDecoder(body).Decode(to) != nil {
		return problem("service")
	}
	return nil
}

func (c *client) action(ctx context.Context, method, path string, in any) error {
	var out api.Result
	if err := c.json(ctx, method, path, in, &out); err != nil {
		return err
	}
	if out.Cleanup {
		fmt.Fprintln(os.Stderr, tr("Deleted. Old encrypted data will be cleaned up in the background.", "已删除。后台会继续清理旧的加密数据。"))
	}
	return nil
}

func (c *client) log(ctx context.Context, cmd command) error {
	path := "/messages?follow=" + fmt.Sprint(cmd.follow)
	if cmd.archived {
		path = "/archives"
	} else if cmd.name == "copy" {
		path += "&limit=1&text=true"
	} else if cmd.n >= 0 {
		path += "&limit=" + fmt.Sprint(cmd.n)
	}
	body, err := c.request(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	found := false
	if cmd.archived {
		notice(tr("History on this computer only (read-only)", "仅本机的历史（只读）"))
	}
	for {
		var ev api.Event
		if err := dec.Decode(&ev); err != nil {
			if cmd.follow && errors.Is(err, io.EOF) {
				return nil
			}
			return problem("service")
		}
		switch ev.Type {
		case "message":
			m := ev.Message
			found = true
			if cmd.name == "copy" {
				text := m.Text
				if terminal(os.Stdout) {
					text = safe(text)
				}
				_, err = io.WriteString(os.Stdout, text)
			} else {
				text := logText(m)
				// A synced copy could have the same ID. Never offer a delete
				// target while displaying the local read-only history.
				when := time.UnixMilli(m.TimeMS).Format("2006-01-02 15:04:05")
				if cmd.archived {
					_, err = fmt.Printf("%s  %s\n", when, text)
				} else {
					id := m.ID
					if !fullID(id) {
						return problem("service")
					}
					if !cmd.fullID {
						id = short(id)
					}
					_, err = fmt.Printf("%s  %s  %s\n", id, when, text)
				}
			}
			if err != nil {
				return problem("output")
			}
		case "network":
			hint()
		case "error":
			return problem(ev.Error)
		case "done":
			if cmd.archived && !found {
				notice(tr("No archived messages.", "暂无存档消息。"))
			}
			if cmd.name == "copy" && !found {
				return problem("empty")
			}
			return nil
		}
	}
}

func logText(m *api.Message) string {
	if m.File == "" {
		return safe(m.Text)
	}
	text := tr("[File] ", "[文件] ") + m.File
	if m.Text != "" {
		text += "  " + m.Text
	}
	return safe(text)
}
