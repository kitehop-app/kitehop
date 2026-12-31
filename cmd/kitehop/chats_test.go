package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
)

func TestChatSelection(t *testing.T) {
	for _, args := range [][]string{
		{"--chat"}, {"--chat", "1234", "log"}, {"--chat", "12345678/../x", "add"},
		{"--chat", "12345678", "stop"}, {"--chat", "12345678", "chats"},
		{"--chat", "12345678", "chat", "join", "work"}, {"chat", "discard"},
		{"chat", "rename", "work"}, {"chat", "create", " "}, {"chat", "join"},
		{"chat", "join", "work", "one", "two"}, {"chat", "join", "work", "  "},
		{"chat", "create", "--help"}, {"chat", "create", "-h"}, {"chat", "join", "--help"}, {"chat", "join", "--name", "work"},
		{"--chat", "12345678", "chat", "rename", "--help"},
		{"chat", "leave"}, {"chat", "dissolve"}, {"--chat", "12345678", "chat", "leave", "--"},
		{"--chat", "12345678", "chat", "dissolve", "-y"}, {"--chat", "12345678", "chat", "leave", "other"},
	} {
		if _, ok := parse(args); ok {
			t.Fatalf("accepted %q", args)
		}
	}
	if literal, ok := parse([]string{"chat", "create", "--", "-work"}); !ok || literal.label != "-work" {
		t.Fatal("missing literal name after --")
	}
	a := chats.Chat{ID: "abcdef0112", Name: "office"}
	b := chats.Chat{ID: "abcdef0134", Name: "office"}
	all := []chats.Chat{a, b}
	for prefix, want := range map[string]problem{"": "chat_required", "abcdef01": "ambiguous", "abcdef02": "chat_missing"} {
		if _, err := selectChat(all, prefix); err != want {
			t.Fatalf("%s returned %v, want %s", prefix, err, want)
		}
	}
	cmd, ok := parse([]string{"--chat", "ABCDEF013", "log", "--archived"})
	if !ok || !cmd.archived {
		t.Fatal("failed to parse archived history")
	}
	if got, err := selectChat(all, cmd.chat); err != nil || !reflect.DeepEqual(got, b) {
		t.Fatalf("wrong chat: %+v, %v", got, err)
	}
}

func testChats(t *testing.T, bin string) {
	a, b := newComputer(t, bin), newComputer(t, bin)
	a.call(t, "", "init")
	b.call(t, "", "init")
	a.call(t, "", "send", "private A")
	b.call(t, "", "send", "private B")
	ids := func(c computer, want int) []string {
		t.Helper()
		out := c.call(t, "", "chats")
		got := regexp.MustCompile(`(?m)^[0-9a-f]{32} `).FindAllString(out, -1)
		if len(got) != want {
			t.Fatalf("expected %d chats, got %q", want, out)
		}
		for i, v := range got {
			got[i] = strings.TrimSpace(v)
		}
		return got
	}
	label := "Shared workspace"
	created := a.call(t, "", "chat", "create", label)
	all := ids(a, 2)
	mainID, other := all[0], all[1]
	if !strings.Contains(created, other) || !strings.Contains(created, label) {
		t.Fatal(created)
	}
	for _, args := range [][]string{
		{}, {"log"}, {"log", "--archived"}, {"copy"}, {"devices"}, {"send", "secret"}, {"send-file", "unused"},
		{"save", "01234567", "unused"}, {"fetch", "01234567"}, {"delete", "01234567"}, {"add"}, {"join"}, {"rejoin"},
	} {
		out, err := a.exec("", args...)
		if err == nil || out != "" || !strings.Contains(err.Error(), "--chat ID") {
			t.Fatalf("unscoped %q: %q %v", args, out, err)
		}
	}
	if out, err := a.exec("secret"); err == nil || out != "" || !strings.Contains(err.Error(), "--chat ID") {
		t.Fatalf("unscoped pipe: %q %v", out, err)
	}
	if _, err := a.exec("", "--chat", other, "chat", "discard"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("discarded initialized chat: %v", err)
	}
	cn := a
	cn.env = append(cn.env, "LC_ALL=zh_CN.UTF-8")
	if out, err := cn.exec("", "log"); err == nil || out != "" || !strings.Contains(err.Error(), "设备组编号") {
		t.Fatalf("missing localized guidance: %q %v", out, err)
	}
	renamed := cn.call(t, "", "--chat", strings.ToUpper(short(other)), "chat", "rename", "工作")
	if !strings.Contains(renamed, "工作") || !strings.Contains(renamed, other) || !strings.Contains(cn.call(t, "", "--chat", other), "工作") {
		t.Fatal(renamed)
	}
	a.call(t, "scoped input", "--chat", other)
	if a.call(t, "", "--chat", mainID, "copy") != "private A" || a.call(t, "", "--chat", other, "copy") != "scoped input" {
		t.Fatal("message scope changed")
	}
	dir := t.TempDir()
	input, output := filepath.Join(dir, "invoice.pdf"), filepath.Join(dir, "download.pdf")
	if err := os.WriteFile(input, []byte("attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	a.call(t, "", "--chat", other, "send-file", input)
	history := a.call(t, "", "--chat", other, "log", "-n", "1")
	if !strings.Contains(history, "invoice.pdf") {
		t.Fatal(history)
	}
	fileID := strings.Fields(history)[0]
	if _, err := a.exec("", "--chat", mainID, "save", fileID, output); err == nil {
		t.Fatal("read a file from a different chat")
	}
	a.call(t, "", "--chat", other, "save", fileID, output)
	if got, err := os.ReadFile(output); err != nil || string(got) != "attachment" {
		t.Fatalf("save returned %q %v", got, err)
	}
	a.call(t, "", "stop")
	if !strings.Contains(a.call(t, "", "chats"), "工作") {
		t.Fatal("renamed chat lost after restart")
	}

	ctl := local(a.dir)
	defer ctl.http.CloseIdleConnections()
	var st api.Status
	if err := ctl.json(t.Context(), "GET", "/chats/"+other+"/status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if _, err := a.exec("", "--chat", other, "add", "--history", "new"); err == nil {
		t.Fatal("accepted primary history mode in secondary chat")
	}
	old := a.start(t, "--chat", other, "add")
	old.expect(t, "Waiting")
	fresh := b.start(t, "chat", "join", "Office", st.Address)
	fresh.expect(t, "Pairing code:")
	old.expect(t, "Enter the 6 digits")
	code := regexp.MustCompile(`Pairing code: ([0-9]{6})`).FindStringSubmatch(fresh.text())
	if len(code) != 2 {
		t.Fatal(fresh.text())
	}
	old.enter(t, code[1])
	fresh.expect(t, "Does the old device say the digits match?")
	fresh.enter(t, "y")
	fresh.wait(t, 0)
	old.wait(t, 0)
	connected := ids(b, 2)
	a.call(t, "", "--chat", other, "send", "for the team")
	eventually(t, "scoped synchronization", func() bool {
		return b.call(t, "", "--chat", connected[1], "copy") == "for the team"
	})
	if b.call(t, "", "--chat", connected[0], "copy") != "private B" || strings.Contains(b.call(t, "", "--chat", connected[1], "log"), "private A") {
		t.Fatal("history crossed a chat boundary")
	}
	again := a.start(t, "--chat", other, "add")
	again.expect(t, "Waiting")
	duplicate := b.start(t, "chat", "join", "Copy", st.Address)
	duplicate.wait(t, 1)
	duplicate.expect(t, "already on this computer")
	if strings.Contains(duplicate.text(), "Pairing code:") {
		t.Fatal("duplicate pairing exposed digits")
	}
	ids(b, 2)
	a.call(t, "", "stop")
	again.wait(t, 1)
	// A candidate left by another window can be explicitly discarded.
	peer := local(b.dir)
	defer peer.http.CloseIdleConnections()
	var candidate chats.Chat
	if err := peer.json(t.Context(), "POST", "/chats", map[string]any{"name": "Empty", "join": true}, &candidate); err != nil {
		t.Fatal(err)
	}
	ids(b, 3)
	show := b.start(t, "--chat", candidate.ID)
	// A bare invocation accepts piped text. Signal EOF to request status.
	if err := show.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	show.wait(t, 0)
	show.expect(t, "kitehop --chat "+candidate.ID+" join")
	show.expect(t, "kitehop --chat "+candidate.ID+" add")
	b.call(t, "", "--chat", candidate.ID, "chat", "discard")
	ids(b, 2)
}

func testChatDepartures(t *testing.T, bin string) {
	c := newComputer(t, bin)
	cn := c
	cn.env = append(cn.env, "LC_ALL=zh_CN.UTF-8")
	primary := strings.Fields(c.call(t, "", "chats"))[0]
	for _, op := range []string{"leave", "dissolve"} {
		if _, err := c.exec("y\n", "--chat", primary, "chat", op); err == nil || !strings.Contains(err.Error(), "default device group") {
			t.Fatalf("allowed %s on the default device group: %v", op, err)
		}
	}
	// Identical names must never substitute for the explicit resolved ID.
	create := func(text string) string {
		t.Helper()
		id := strings.Fields(c.call(t, "", "chat", "create", "Office"))[0]
		c.call(t, "", "--chat", id, "send", text)
		return id
	}
	one, two := create("keep this"), create("remove this")
	for _, tc := range []struct{ op, in, effect string }{
		{"leave", "n\n", "Other devices keep the device group"},
		{"dissolve", "", "for all devices"},
		{"dissolve", "invalid\n", "read-only"},
	} {
		if _, err := c.exec(tc.in, "--chat", one, "chat", tc.op); err == nil ||
			!strings.Contains(err.Error(), tc.effect) || !strings.Contains(err.Error(), one) || !strings.Contains(err.Error(), "Canceled") {
			t.Fatalf("missing confirmation for %s: %v", tc.op, err)
		}
	}
	if c.call(t, "", "--chat", one, "copy") != "keep this" || strings.Contains(c.call(t, "", "chats"), "dissolved") {
		t.Fatal("cancellation changed local history")
	}
	confirm := cn.start(t, "--chat", one, "chat", "dissolve")
	confirm.expect(t, "所有设备")
	confirm.expect(t, "只能查看")
	confirm.enter(t, "y")
	confirm.wait(t, 0)
	c.call(t, "", "stop")
	if !strings.Contains(c.call(t, "", "chats"), "dissolved") || !strings.Contains(cn.call(t, "", "--chat", one), "本机只读") {
		t.Fatal("missing dissolved chat state after restart")
	}
	if !strings.Contains(c.call(t, "", "--chat", one, "log", "-f"), "keep this") {
		t.Fatal("missing local history")
	}
	if _, err := c.exec("", "--chat", one, "chat", "rename", "Home"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatal("missing service read-only error", err)
	}
	if _, err := cn.exec("", "--chat", one, "send", "blocked"); err == nil || !strings.Contains(err.Error(), "已解散") {
		t.Fatal("missing localized read-only error", err)
	}
	c.call(t, "y\n", "--chat", two, "chat", "leave")
	if strings.Contains(c.call(t, "", "chats"), two) || c.call(t, "", "--chat", one, "copy") != "keep this" {
		t.Fatal("leaving one chat affected the other")
	}
	erase := c.start(t, "--chat", one, "chat", "leave")
	erase.expect(t, "read-only history and files")
	erase.enter(t, "y")
	erase.wait(t, 0)
	if got := c.call(t, "", "chats"); !strings.Contains(got, primary) || strings.Contains(got, one) || strings.Contains(got, two) {
		t.Fatal("wrong chat removed")
	}
}

func testImplicitChat(t *testing.T, bin string) {
	a, b := newComputer(t, bin), newComputer(t, bin)
	for _, args := range [][]string{{"chat", "create", "--help"}, {"chat", "join", "--name", "work"}} {
		bad := a.start(t, args...)
		bad.wait(t, 2)
		bad.expect(t, "Usage")
	}
	if _, err := os.Stat(filepath.Join(a.dir, "local")); !os.IsNotExist(err) {
		t.Fatal("help initialized a device", err)
	}
	only := a.call(t, "", "chats")
	mainID := strings.Fields(only)[0]
	if _, err := a.exec("", "--chat", mainID, "chat", "discard"); err == nil || !strings.Contains(err.Error(), "default device group") {
		t.Fatal("unpaired default could be discarded", err)
	}
	if _, err := a.exec("", "chat", "create", strings.Repeat("x", 129)); err == nil || !strings.Contains(err.Error(), "128 UTF-8 bytes") {
		t.Fatal("invalid name not rejected", err)
	}
	if got := a.call(t, "", "chats"); got != only {
		t.Fatalf("unexpected change: %s", got)
	}
	// The implicit /add must keep using the same chat for /answer even
	// after a second client creates a new conversation.
	old := a.start(t, "add")
	old.expect(t, "Share available history")
	old.enter(t, "y")
	old.expect(t, "Waiting")
	old.expect(t, "kitehop chat join NAME")
	addr := a.status(t).Address
	a.call(t, "", "chat", "create", "Work")
	fresh := b.start(t, "join", addr)
	fresh.expect(t, "Pairing code:")
	old.expect(t, "Enter the 6 digits")
	digits := regexp.MustCompile(`Pairing code: ([0-9]{6})`).FindStringSubmatch(fresh.text())
	if len(digits) != 2 {
		t.Fatal(fresh.text())
	}
	old.enter(t, digits[1])
	fresh.expect(t, "Does the old device say the digits match?")
	fresh.enter(t, "y")
	fresh.wait(t, 0)
	old.wait(t, 0)
	if !strings.Contains(a.call(t, "", "--chat", mainID, "devices"), short(b.status(t).ID)) {
		t.Fatal("pairing finished in the wrong chat")
	}
}

func chatResponse(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(b)))}
}

func TestInterruptedNewChat(t *testing.T) {
	chat := chats.Chat{ID: strings.Repeat("c", 32), Device: strings.Repeat("d", 64)}
	path := "/chats/" + chat.ID
	for _, code := range []string{"join", "pending"} {
		t.Run(code, func(t *testing.T) {
			deletes := 0
			c := client{http: http.Client{Transport: fileTransport(func(r *http.Request) *http.Response {
				switch r.Method + " " + r.URL.Path {
				case "POST /chats":
					return chatResponse(200, chat)
				case "GET " + path + "/status":
					return chatResponse(200, api.Status{Version: version, ID: chat.Device})
				case "POST " + path + "/join":
					return chatResponse(200, api.Event{Type: "error", Error: code})
				case "DELETE " + path:
					deletes++
					if code == "pending" {
						return chatResponse(409, api.Result{Error: "grouped"})
					}
					return chatResponse(200, api.Result{})
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					return nil
				}
			})}}
			err := c.newChat(t.Context(), command{name: "chat", op: "join", label: "Work"})
			if deletes != 1 || (code == "join" && err != problem("chat_join")) || (code == "pending" && (err == nil || !strings.Contains(err.Error(), "kitehop --chat "+chat.ID+" join"))) {
				t.Fatalf("wrong recovery guidance: %v (%d deletes)", err, deletes)
			}
		})
	}
}

func TestCancelledChatCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, code := range []string{"busy", "not_found", "grouped", "timeout"} {
		t.Run(code, func(t *testing.T) {
			attempts := 0
			c := client{chat: strings.Repeat("d", 32)}
			c.http.Transport = fileTransport(func(r *http.Request) *http.Response {
				attempts++
				if r.Method != "DELETE" || r.URL.Path != "/chats/"+c.chat || r.Context().Err() != nil {
					t.Fatal("cleanup lost its scope or inherited cancellation")
				}
				if attempts > 1 {
					return chatResponse(200, api.Result{})
				}
				if code == "timeout" {
					if _, ok := r.Context().Deadline(); !ok {
						t.Fatal("cleanup has no deadline")
					}
					<-r.Context().Done()
					return chatResponse(409, api.Result{Error: "busy"})
				}
				return chatResponse(409, api.Result{Error: code})
			})
			ok := c.discardEmpty(ctx)
			if ok != (code == "busy" || code == "not_found") || attempts > 2 || (attempts == 2) != (code == "busy") {
				t.Fatalf("cleanup returned %t after %d attempts", ok, attempts)
			}
		})
	}
}

func TestHistorySelection(t *testing.T) {
	for _, choice := range []string{"all", "new"} {
		c, ok := parse([]string{"add", "--history", choice})
		if !ok || c.history != choice {
			t.Fatalf("missing explicit history option %q", choice)
		}
	}
	for _, choice := range []string{"", "unknown", "ALL"} {
		if _, ok := parse([]string{"add", "--history", choice}); ok {
			t.Fatal("unexpected choice accepted")
		}
	}
}
