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
	literal := cmd.op != "discard" && len(args) > 0 && args[0] == "--"
	if literal {
		args = args[1:]
	}
	switch cmd.op {
	case "discard":
		return cmd, cmd.chat != "" && len(args) == 0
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

func showChat(chat chats.Chat) error {
	name := chat.Name
	if name == "" {
		name = tr("My devices", "我的设备")
	}
	state := tr("set up", "已设置")
	switch {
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
	if cmd.op == "discard" {
		if chat.Primary || chat.Grouped || chat.Pending {
			return problem("chat_discard")
		}
		if err := c.action(ctx, "DELETE", "", nil); err != nil {
			return chatError(err)
		}
		notice(tr("Empty chat discarded.", "已移除空对话。"))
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
			fmt.Fprintf(os.Stderr, tr("Check this chat with kitehop --chat %s. To resume pairing, run kitehop --chat %s join.\n",
				"用 kitehop --chat %s 查看此对话。继续配对请运行 kitehop --chat %s join。\n"), chat.ID, chat.ID)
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
