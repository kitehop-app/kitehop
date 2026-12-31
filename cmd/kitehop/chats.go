package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/chats"
)

func chatPrefix(s string) bool {
	return len(s) >= 8 && len(s) <= 32 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == ""
}

func parseChat(cmd command, args []string) (command, bool) {
	if len(args) == 0 {
		return cmd, false
	}
	cmd.op, args = args[0], args[1:]
	switch cmd.op {
	case "discard", "leave", "dissolve":
		return cmd, cmd.chat != "" && len(args) == 0
	}
	literal := len(args) > 0 && args[0] == "--"
	if literal {
		args = args[1:]
	}
	switch cmd.op {
	case "rename":
		if cmd.chat == "" {
			return cmd, false
		}
	case "create", "join":
		if cmd.chat != "" {
			return cmd, false
		}
		if cmd.op == "join" && len(args) == 2 {
			cmd.arg, args = args[1], args[:1]
			if strings.TrimSpace(cmd.arg) == "" || !utf8.ValidString(cmd.arg) || strings.HasPrefix(strings.TrimSpace(cmd.arg), "-") {
				return cmd, false
			}
		}
	default:
		return cmd, false
	}
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" || !utf8.ValidString(args[0]) {
		return cmd, false
	}
	cmd.label = strings.TrimSpace(args[0])
	return cmd, literal || !strings.HasPrefix(cmd.label, "-")
}

func (c *client) invocation(command string) string {
	if c.explicit {
		return "kitehop --chat " + c.chat + " " + command
	}
	return "kitehop " + command
}

func warnFallback(st api.Status) {
	if st.Fallback {
		fmt.Fprintln(os.Stderr, tr("Warning: Secret Service is unavailable. Keys are stored in unencrypted files accessible to your user.", "注意：Secret Service 不可用。密钥保存在仅当前用户可读的未加密文件中。"))
	}
}

func validChat(chat chats.Chat) bool {
	return len(chat.ID) == 32 && strings.Trim(chat.ID, "0123456789abcdef") == "" && fullID(chat.Device)
}

func (c *client) chats(ctx context.Context) ([]chats.Chat, error) {
	var list chats.List
	if err := c.json(ctx, "GET", "/chats", nil, &list); err != nil {
		return nil, err
	}
	if len(list.Chats) == 0 {
		return nil, problem("service")
	}
	for i, chat := range list.Chats {
		if !validChat(chat) || chat.Primary != (i == 0) {
			return nil, problem("service")
		}
	}
	return list.Chats, nil
}

// The local label is intentionally not a selector. Two chats can have the
// same display name, and renaming one must never redirect a command.
func selectChat(all []chats.Chat, prefix string) (chats.Chat, error) {
	if prefix == "" && len(all) != 1 {
		return chats.Chat{}, problem("chat_required")
	}
	var selected chats.Chat
	for _, chat := range all {
		if strings.HasPrefix(chat.ID, prefix) {
			if selected.ID != "" {
				return chats.Chat{}, problem("ambiguous")
			}
			selected = chat
		}
	}
	if selected.ID == "" {
		return chats.Chat{}, problem("chat_missing")
	}
	return selected, nil
}

func localHistoryLabel() string {
	return tr("dissolved · read-only on this computer", "已解散 · 本机只读")
}

func showChat(chat chats.Chat) error {
	name := chat.Name
	if name == "" {
		name = tr("My devices", "我的设备")
	}
	state := tr("set up", "已设置")
	switch {
	case chat.Dissolved:
		state = localHistoryLabel()
	case chat.Pending:
		state = tr("pairing pending", "配对待确认")
	case !chat.Grouped:
		state = tr("not paired", "未配对")
	}
	if _, err := fmt.Printf("%s  %s  %s\n", chat.ID, safe(name), state); err != nil {
		return problem("output")
	}
	return nil
}

func (c *client) chatStatus(ctx context.Context, chat chats.Chat) (api.Status, error) {
	var st api.Status
	err := c.json(ctx, "GET", "/status", nil, &st)
	switch {
	case errors.Is(err, problem("not_found")):
		return st, problem("chat_missing")
	case err != nil:
		return st, err
	case st.Version != version:
		return st, problem("version")
	case st.ID != chat.Device:
		return st, problem("busy")
	}
	return st, nil
}

func (c *client) editChat(ctx context.Context, cmd command, chat chats.Chat) error {
	if cmd.op == "leave" || cmd.op == "dissolve" {
		return c.depart(ctx, chat, cmd.op == "dissolve")
	}
	if cmd.op == "discard" {
		if chat.Primary || chat.Grouped || chat.Pending {
			return problem("chat_discard")
		}
		if err := c.action(ctx, "DELETE", "", nil); err != nil {
			return chatError(err)
		}
		notice(tr("Empty device group discarded.", "已移除空设备组。"))
		return nil
	}
	var updated chats.Chat
	if err := c.json(ctx, "POST", "/name", map[string]string{"name": cmd.label}, &updated); err != nil {
		return chatError(err)
	}
	if !validChat(updated) || updated.ID != chat.ID {
		return problem("service")
	}
	return showChat(updated)
}

func (c *client) depart(ctx context.Context, chat chats.Chat, dissolve bool) error {
	if !c.explicit || c.chat != chat.ID || !validChat(chat) {
		return problem("chat_required")
	}
	if chat.Primary {
		return problem("chat_default")
	}
	if chat.Pending || chat.Incoming || !chat.Grouped {
		return problem("chat_inactive")
	}
	path := "/leave"
	prompt := tr("Leave “%s” (%s)? This permanently deletes the message history and files on this computer. Other devices keep the device group. [y/n] ",
		"退出「%s」（%s）？本机的消息记录和文件将永久删除，其他设备仍可继续使用此设备组。[y/n] ")
	done := tr("Left the device group and deleted the local copy.", "已退出设备组并删除本机副本。")
	switch {
	case dissolve && chat.Dissolved:
		return problem("read_only")
	case dissolve && !chat.CanDissolve:
		return problem("chat_forbidden")
	case dissolve:
		path = "/dissolve"
		prompt = tr("Dissolve “%s” (%s) for all devices? Sync will stop. Each device will keep its existing history locally, read-only. This cannot be undone. [y/n] ",
			"为所有设备解散「%s」（%s）？同步将停止，已有历史仅在各自设备上保留，只能查看。此操作无法撤销。[y/n] ")
		done = tr("Device group dissolved. Local history is now read-only.", "设备组已解散，本机历史仅供查看。")
	case chat.Dissolved:
		prompt = tr("Permanently delete the read-only history and files for “%s” (%s) from this computer? Copies on other devices won't change. [y/n] ",
			"永久删除「%s」（%s）在本机的只读历史和文件？其他设备上的副本不受影响。[y/n] ")
		done = tr("Local history deleted.", "已删除本机历史。")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case answer := <-ask(fmt.Sprintf(prompt, safe(chat.Name), chat.ID), false):
		if answer != "y" {
			return problem("cancel")
		}
	}
	// The selection is already resolved. Bind confirmation to the same
	// local device even if it re-pairs while the prompt is open.
	var result api.Result
	err := c.json(ctx, "POST", path, map[string]string{"device": chat.Device}, &result)
	switch err {
	case problem("forbidden"):
		return problem("chat_forbidden")
	case problem("busy"), problem("expired"):
		return problem("chat_changed")
	case nil:
		if result.Cleanup {
			fmt.Fprintln(os.Stderr, tr("Device group removed. Local data cleanup is still pending.", "设备组已移除，本机数据尚未清理完毕。"))
		} else {
			notice(done)
		}
		return nil
	default:
		return chatError(err)
	}
}

func chatError(err error) error {
	switch err {
	case problem("name"):
		return problem("chat_name")
	case problem("not_found"):
		return problem("chat_missing")
	case problem("grouped"):
		return problem("chat_discard")
	}
	return err
}

func (c *client) newChat(ctx context.Context, cmd command) error {
	joining := cmd.op == "join"
	var chat chats.Chat
	if err := c.json(ctx, "POST", "/chats", map[string]any{"name": cmd.label, "join": joining}, &chat); err != nil {
		return chatError(err)
	}
	if !validChat(chat) || chat.Primary || chat.Pending || chat.Grouped == joining {
		return problem("service")
	}
	if !joining {
		return showChat(chat)
	}
	c.chat, c.explicit = chat.ID, true
	st, err := c.chatStatus(ctx, chat)
	if err == nil {
		err = c.pair(ctx, command{name: "join", arg: cmd.arg}, st)
	}
	if err != nil {
		// Discard only the slot created by this invocation. The service
		// refuses deletion during enrollment and after any durable result.
		if !c.discardEmpty(ctx) {
			if errors.Is(err, problem("pending")) {
				return fmt.Errorf(tr("Pairing result unknown. Keep the other device online and run %s to check.",
					"配对结果待确认。请保持另一台设备在线，运行 %s 查询。"), c.invocation("join"))
			}
			fmt.Fprintf(os.Stderr, tr("Check this device group with kitehop --chat %s. To resume pairing, run kitehop --chat %s join.\n",
				"用 kitehop --chat %s 查看此设备组。继续配对请运行 kitehop --chat %s join。\n"), chat.ID, chat.ID)
		} else if errors.Is(err, problem("join")) {
			return problem("chat_join")
		}
		return err
	}
	chat.Grouped = true
	return showChat(chat)
}

func (c *client) discardEmpty(ctx context.Context) bool {
	// Ctrl+C can arrive before the server releases the pairing request.
	// Retry only an explicit busy refusal, never an uncertain deletion.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	for {
		err := c.action(cleanup, "DELETE", "", nil)
		if !errors.Is(err, problem("busy")) {
			return err == nil || errors.Is(err, problem("not_found"))
		}
		select {
		case <-cleanup.Done():
			return false
		case <-time.After(25 * time.Millisecond):
		}
	}
}
