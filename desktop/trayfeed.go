package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/browser"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// The primary subscription keeps the tray language current even with notifications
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
	f.subscribe(ctx, t)
}

// Keep one subscription per chat without sharing identity or message IDs.
// Serialize deliveries so the opt-in and rate limit apply to the whole app.
func (f *trayFeed) subscribe(ctx context.Context, t http.RoundTripper) {
	type update struct {
		scope, device string
		multiple      bool
		event         api.Event
	}
	inbox := make(chan update)
	var wg sync.WaitGroup
	defer wg.Wait()
	watched := map[string]context.CancelFunc{}
	add := func(scope string) {
		life, cancel := context.WithCancel(ctx)
		watched[scope] = cancel
		wg.Go(func() {
			for life.Err() == nil {
				var device string
				listen(life, t, scope, func(e api.Event, multiple bool) {
					if e.Type == "ready" {
						device = e.ID
					}
					select {
					case inbox <- update{scope, device, multiple, e}:
					case <-life.Done():
					}
				})
				select {
				case <-life.Done():
					return
				case <-time.After(time.Second):
				}
			}
		})
	}
	add("")
	reload := func() bool {
		var list struct {
			Chats []struct {
				ID      string
				Primary bool
			}
		}
		if !readJSON(ctx, t, "/chats", &list, 1<<20) || len(list.Chats) == 0 {
			return false
		}
		active := map[string]bool{"": true}
		for _, c := range list.Chats {
			if c.Primary {
				continue
			}
			if len(c.ID) != 32 || strings.Trim(c.ID, "0123456789abcdef") != "" {
				return false
			}
			active["/chats/"+c.ID] = true
		}
		for scope, cancel := range watched {
			if !active[scope] {
				cancel()
				delete(watched, scope)
			}
		}
		for scope := range active {
			if watched[scope] == nil {
				add(scope)
			}
		}
		return true
	}
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-retry:
			retry = nil
			if !reload() {
				retry = time.After(3 * time.Second)
			}
		case msg := <-inbox:
			if watched[msg.scope] == nil {
				continue
			}
			switch msg.event.Type {
			case "ready", "preferences", "refresh", "chats":
				if msg.scope != "" {
					continue
				}
				if msg.event.Type != "chats" {
					var prefs api.Preferences
					if localJSON(ctx, t, "/preferences", &prefs) {
						f.language(prefs.Language)
					}
				}
				if msg.multiple && msg.event.Type != "preferences" {
					retry = nil
					if !reload() {
						retry = time.After(3 * time.Second)
					}
				}
			case "message":
				f.notifyChat(ctx, t, msg.scope, msg.device, msg.event.ID)
			}
		}
	}
}

func (f *trayFeed) notify(ctx context.Context, t http.RoundTripper, device, id string) {
	f.notifyChat(ctx, t, "", device, id)
}
func (f *trayFeed) notifyChat(ctx context.Context, t http.RoundTripper, scope, device, id string) {
	sender := f.sender.Load()
	opened := f.window.opened.Load()
	if sender == nil || f.window.current.Load() != nil || time.Since(f.last) < 3*time.Second {
		return
	}
	if len(device) != 64 || len(id) != 64 || strings.Trim(device+id, "0123456789abcdef") != "" {
		return
	}
	var msg api.Notification
	if !localJSON(ctx, t, scope+"/notification/"+id+"?device="+device, &msg) {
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
	return readJSON(ctx, t, path, v, 4096)
}
func readJSON(ctx context.Context, t http.RoundTripper, path string, v any, limit int64) bool {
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
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	return err == nil && int64(len(b)) <= limit && json.Unmarshal(b, v) == nil
}

func listen(ctx context.Context, t http.RoundTripper, scope string, receive func(api.Event, bool)) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+scope+"/events", nil)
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
		receive(event, res.Header.Get("KiteHop-Chats") == "1")
	}
}
