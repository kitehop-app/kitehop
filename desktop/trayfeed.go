package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// One subscription keeps the tray language current even with notifications
// turned off. The service decides which details may leave the device API.
type trayFeed struct {
	window   *shell
	system   bool
	language func(string)
	sender   atomic.Pointer[delivery]
	last     time.Time
}

type delivery struct {
	calls *notificationCalls
	send  func(notifications.NotificationOptions) error
}

// Linux notifications may render markup. Quotes are plain text in the
// body and should stay readable even on desktops without markup support.
var escapeBody = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (f *trayFeed) run(ctx context.Context) {
	t := browser.LocalTransport(f.window.dir)
	defer t.CloseIdleConnections()
	for ctx.Err() == nil {
		var device string
		listen(ctx, t, func(e api.Event) {
			switch e.Type {
			case "ready", "preferences", "refresh":
				if e.Type == "ready" {
					device = e.ID
				}
				var prefs api.Preferences
				if localJSON(ctx, t, "/preferences", &prefs) {
					f.language(prefs.Language)
				}
			case "message":
				f.notify(ctx, t, device, e.ID)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (f *trayFeed) notify(ctx context.Context, t http.RoundTripper, device, id string) {
	sender := f.sender.Load()
	opened := f.window.opened.Load()
	if sender == nil || f.window.current.Load() != nil || time.Since(f.last) < 3*time.Second {
		return
	}
	if len(device) != 64 || len(id) != 64 || strings.Trim(device+id, "0123456789abcdef") != "" {
		return
	}
	var msg api.Notification
	if !localJSON(ctx, t, "/notification/"+id+"?device="+device, &msg) {
		return
	}
	_ = sender.calls.call(ctx, func() error {
		// A new window or a new opt-in invalidates a pending delivery.
		if f.sender.Load() != sender || f.window.current.Load() != nil || f.window.opened.Load() != opened {
			return nil
		}
		body := notificationBody(msg, f.system)
		if runtime.GOOS == "linux" {
			body = escapeBody.Replace(body)
		}
		f.last = time.Now()
		return sender.send(notifications.NotificationOptions{ID: rand.Text(), Title: "KiteHop", Body: body})
	})
}

func notificationBody(msg api.Notification, system bool) string {
	chinese := inChinese(msg.Language, system)
	if msg.Source != "" && (msg.Preview == "source" || msg.Preview == "full") {
		if msg.Preview == "full" && msg.Text != "" {
			if chinese {
				return msg.Source + "：" + msg.Text
			}
			return msg.Source + ": " + msg.Text
		}
		if chinese {
			return "来自 " + msg.Source + " 的新消息"
		}
		return "New message from " + msg.Source
	}
	if chinese {
		return "有新消息"
	}
	return "New message"
}

func localJSON(ctx context.Context, t http.RoundTripper, path string, v any) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return false
	}
	res, err := t.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	// The only responses are fixed-size settings or a short, single-line notification.
	b, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	return err == nil && len(b) <= 4096 && json.Unmarshal(b, v) == nil
}

func listen(ctx context.Context, t *http.Transport, receive func(api.Event)) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/events", nil)
	if err != nil {
		return
	}
	res, err := t.RoundTrip(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return
	}
	dec := json.NewDecoder(res.Body)
	for ctx.Err() == nil {
		var event api.Event
		if err := dec.Decode(&event); err != nil {
			return
		}
		receive(event)
	}
}
