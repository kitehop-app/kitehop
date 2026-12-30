package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/desktop/internal/applock"
	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

func TestEscapedNotificationBody(t *testing.T) {
	got := escapeBody.Replace(`Alice's "Mac": <b>a & b</b>`)
	if got != `Alice's "Mac": &lt;b&gt;a &amp; b&lt;/b&gt;` {
		t.Fatal(got)
	}
}

func TestNotificationBody(t *testing.T) {
	for _, tc := range []struct {
		mode, lang, source, text string
		system                   bool
		want                     string
	}{
		{"private", "zh", "Desk", "hello", false, "有新消息"},
		{"private", "en", "Desk", "hello", true, "New message"},
		{"source", "en", "Desk", "hello", true, "New message from Desk"},
		{"source", "zh", "书房", "hello", false, "来自 书房 的新消息"},
		{"full", "en", "Desk", "tomorrow", true, "Desk: tomorrow"},
		{"full", "zh", "书房", "明天见 🪁", false, "书房：明天见 🪁"},
		{"full", "system", "Desk", "", true, "来自 Desk 的新消息"},
		{"full", "system", "", "private", false, "New message"},
		{"unknown", "zh", "Desk", "private", false, "有新消息"},
	} {
		n := api.Notification{Preferences: api.Preferences{Language: tc.lang, Preview: tc.mode}, Source: tc.source, Text: tc.text}
		if got := notificationBody(n, tc.system); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.lang, tc.mode, got, tc.want)
		}
	}
}

type localRequest func(*http.Request) *http.Response

func (fn localRequest) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r), nil }

func TestTrayDelivery(t *testing.T) {
	device, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	ctx := t.Context()
	f := &trayFeed{window: new(shell)}
	calls, sent := 0, 0
	sender := &delivery{calls: new(notificationCalls), send: func(n notifications.NotificationOptions) error {
		sent++
		if n.ID == "" || n.Title != "KiteHop" || n.Body != "来自 书房 的新消息" {
			t.Errorf("unexpected notification: %+v", n)
		}
		return nil
	}}
	var during func()
	request := localRequest(func(r *http.Request) *http.Response {
		calls++
		if r.Method != "GET" || r.URL.RequestURI() != "/notification/"+id+"?device="+device {
			t.Fatal("unexpected request", r.URL)
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("missing timeout")
		}
		if during != nil {
			during()
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"language":"zh","preview":"source","source":"书房","text":"never show this"}`))}
	})
	f.notifyChat(ctx, request, "", device, id) // not enabled
	f.sender.Store(sender)
	f.notifyChat(ctx, request, "", "", id)
	f.notifyChat(ctx, request, "", device, "../status")
	f.window.current.Store(new(view))
	f.notifyChat(ctx, request, "", device, id)
	f.window.current.Store(nil)
	if calls != 0 {
		t.Fatal("unnecessary notification lookup")
	}
	during = func() { f.sender.Store(nil) }
	f.notifyChat(ctx, request, "", device, id)
	f.sender.Store(sender)
	during = func() { f.window.opened.Add(1) }
	f.notifyChat(ctx, request, "", device, id)
	during = func() { f.sender.Store(&delivery{calls: sender.calls, send: sender.send}) }
	f.notifyChat(ctx, request, "", device, id)
	if calls != 3 || sent != 0 {
		t.Fatal("late notification after disabling or opening a window")
	}
	during = nil
	f.notifyChat(ctx, request, "", device, id)
	f.notifyChat(ctx, request, "", device, id)
	if calls != 4 || sent != 1 {
		t.Fatal("expected one notification with burst suppression", calls, sent)
	}
}

func TestLockedTrayDelivery(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local", "app-lock-enabled"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	w := &shell{lock: applock.Open(dir)}
	if w.lock == nil {
		t.Skip("no native app lock")
	}
	f := &trayFeed{window: w}
	var body string
	f.sender.Store(&delivery{calls: new(notificationCalls), send: func(n notifications.NotificationOptions) error {
		body = n.Body
		return nil
	}})
	transport := localRequest(func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"language":"en","preview":"full","source":"Other","text":"do not show"}`))}
	})
	f.notifyChat(t.Context(), transport, "", strings.Repeat("a", 64), strings.Repeat("b", 64))
	if body != "New message" {
		t.Fatal("locked tray exposed message details")
	}
}

func TestTrayRejectsUnavailablePayload(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{204, ""}, {404, ""}, {200, "{"}, {200, `{"preview":"full"}` + strings.Repeat(" ", 4096)},
	} {
		f := &trayFeed{window: new(shell)}
		f.sender.Store(&delivery{calls: new(notificationCalls), send: func(notifications.NotificationOptions) error { t.Fatal("unexpected delivery"); return nil }})
		transport := localRequest(func(r *http.Request) *http.Response {
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}
		})
		f.notifyChat(t.Context(), transport, "", strings.Repeat("1", 64), strings.Repeat("2", 64))
	}
}

func TestTrayLanguageWithoutNotificationPermission(t *testing.T) {
	dir, ended := device(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	got := make(chan string, 2)
	tray := &trayFeed{window: &shell{dir: dir}, language: func(s string) {
		select {
		case got <- s:
		case <-ctx.Done():
		}
	}}
	done := make(chan struct{})
	go func() { defer close(done); tray.run(ctx) }()
	for i, want := range []string{"en", "zh"} {
		select {
		case lang := <-got:
			if lang != want {
				t.Fatalf("language %d: got %q, want %q", i, lang, want)
			}
		case <-ctx.Done():
			t.Fatal("tray did not receive updated preferences")
		}
	}
	cancel()
	for _, ch := range []<-chan struct{}{done, ended} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("tray subscription leaked")
		}
	}
}

func TestTrayUsesMessageChat(t *testing.T) {
	device, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	chat := strings.Repeat("c", 32)
	scope := "/chats/" + chat
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	delivered := make(chan string, 1)
	f := &trayFeed{window: new(shell), language: func(string) {}}
	f.sender.Store(&delivery{calls: new(notificationCalls), send: func(n notifications.NotificationOptions) error {
		select {
		case delivered <- n.Body:
		case <-ctx.Done():
		}
		return nil
	}})
	transport := localRequest(func(r *http.Request) *http.Response {
		body := ""
		switch r.URL.RequestURI() {
		case "/events":
			body = `{"type":"ready","id":"` + strings.Repeat("d", 64) + `"}`
		case "/preferences":
			body = `{"language":"en"}`
		case "/chats":
			body = `{"chats":[{"primary":true},{"id":"` + chat + `"}]}`
		case scope + "/events":
			body = `{"type":"ready","id":"` + device + `"} {"type":"message","id":"` + id + `"}`
		case scope + "/notification/" + id + "?device=" + device:
			body = `{"language":"en","preview":"source","source":"Office"}`
		default:
			t.Error("unexpected chat request", r.URL.Path)
		}
		return &http.Response{Header: http.Header{"Kitehop-Chats": {"1"}}, StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
	})
	done := make(chan struct{})
	go func() { defer close(done); f.subscribe(ctx, transport) }()
	select {
	case body := <-delivered:
		if body != "New message from Office" {
			t.Error(body)
		}
	case <-ctx.Done():
		t.Error("missing notification")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("leaked subscriptions")
	}
}
