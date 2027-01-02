package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/record"
)

var version = "dev"

type command struct {
	history         string
	primary         bool
	dissolved       bool
	name, arg, path string
	chat, op, label string
	n               int
	follow          bool
	fullID          bool
	archived        bool
	abandon         bool
}

func parse(args []string) (command, bool) {
	cmd := command{n: -1}
	if len(args) != 0 && args[0] == "--chat" {
		if len(args) < 2 || !chatPrefix(args[1]) {
			return cmd, false
		}
		cmd.chat, args = strings.ToLower(args[1]), args[2:]
	}
	if len(args) == 0 {
		return cmd, true
	}
	cmd.name, args = args[0], args[1:]
	flags := flag.NewFlagSet("kitehop", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch cmd.name {
	case "help", "-h", "--help", "version", "run", "stop", "chats":
		return cmd, cmd.chat == "" && len(args) == 0
	case "chat":
		return parseChat(cmd, args)
	case "add":
		if len(args) == 0 {
			return cmd, true
		}
		if len(args) > 2 || !strings.HasPrefix(args[0], "-") {
			return cmd, false
		}
		flags.StringVar(&cmd.history, "history", "", "")
		if flags.Parse(args) != nil || flags.NArg() != 0 || flags.NFlag() != 1 || (len(args) == 2 && strings.Contains(args[0], "=")) {
			return cmd, false
		}
		return cmd, cmd.history == "all" || cmd.history == "new"
	case "devices", "copy":
		return cmd, len(args) == 0
	case "init":
		flags.StringVar(&cmd.arg, "name", "", "")
		ok := flags.Parse(args) == nil && flags.NArg() == 0 && (flags.NFlag() == 0 || strings.TrimSpace(cmd.arg) != "")
		return cmd, ok
	case "log":
		if len(args) == 1 && args[0] == "--archived" {
			cmd.archived = true
			return cmd, true
		}
		flags.IntVar(&cmd.n, "n", -1, "")
		flags.BoolVar(&cmd.follow, "f", false, "")
		flags.BoolVar(&cmd.fullID, "full-id", false, "")
		if flags.Parse(args) != nil || flags.NArg() != 0 {
			return cmd, false
		}
		ok := true
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "n" && cmd.n < 0 {
				ok = false
			}
		})
		return cmd, ok
	case "rejoin":
		if len(args) == 1 && args[0] == "--abandon" {
			cmd.abandon = true
			return cmd, true
		}
		if len(args) > 0 && strings.HasPrefix(args[0], "-") {
			return cmd, false
		}
		fallthrough
	case "send", "join":
		if len(args) == 0 {
			return cmd, true
		}
	case "save":
		if len(args) != 2 || args[1] == "" {
			return cmd, false
		}
		cmd.path, args = args[1], args[:1]
	case "connect", "delete", "remove", "send-file", "fetch":
	default:
		return cmd, false
	}
	if len(args) != 1 || args[0] == "" || cmd.name != "send-file" && !utf8.ValidString(args[0]) {
		return cmd, false
	}
	cmd.arg = args[0]
	switch cmd.name {
	case "delete", "fetch", "save":
		if len(cmd.arg) < 8 || len(cmd.arg) > 64 || strings.Trim(strings.ToLower(cmd.arg), "0123456789abcdef") != "" {
			return cmd, false
		}
	}
	return cmd, true
}

func main() { os.Exit(mainCode()) }

func mainCode() int {
	zh = useChinese()
	cmd, ok := parse(os.Args[1:])
	if !ok {
		usage(os.Stderr)
		return 2
	}
	switch cmd.name {
	case "version":
		fmt.Println("kitehop", version)
		return 0
	case "help", "-h", "--help":
		usage(os.Stdout)
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := execute(ctx, cmd)
	if err == nil || ctx.Err() != nil && cmd.follow {
		return 0
	}
	var network *url.Error
	if errors.As(err, &network) {
		err = problem("service")
	}
	if ctx.Err() != nil {
		err = problem("cancel")
	}
	if cmd.name == "run" && os.Getenv(startupReport) == "1" {
		fmt.Fprint(os.Stdout, err)
		return 1
	}
	fmt.Fprintln(os.Stderr, "kitehop:", err)
	return 1
}

func execute(ctx context.Context, cmd command) error {
	if cmd.name == "" && piped() || cmd.name == "send" && cmd.arg == "" {
		if terminal(os.Stdin) {
			fmt.Fprintln(os.Stderr, tr("Type the text, then send EOF (Ctrl+D on Unix, Ctrl+Z then Enter on Windows).", "输入文字，完成后按 Ctrl+D（Windows 按 Ctrl+Z 再回车）。"))
		}
		var text string
		var err error
		done := make(chan struct{})
		go func() { text, err = readText(os.Stdin); close(done) }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
		if err != nil {
			return err
		}
		if text != "" {
			cmd.name, cmd.arg = "send", text
		}
	}
	if cmd.name == "send" {
		if len(cmd.arg) > record.MaxTextSize {
			return tooLarge(int64(len(cmd.arg)))
		}
		if cmd.arg == "" {
			return problem("text")
		}
	}
	dir, err := home.DataDir(os.Getenv("KITEHOP_DIR"))
	if err != nil {
		return problem("directory")
	}
	if cmd.name == "run" {
		return run(ctx, dir)
	}
	c := local(dir)
	defer c.http.CloseIdleConnections()
	st, err := c.ready(ctx, cmd.name != "stop")
	if err != nil {
		return err
	}
	if st.ID != "" && st.Version != version {
		if cmd.name != "stop" {
			return problem("version")
		}
		fmt.Fprintln(os.Stderr, problem("version"))
	}
	if st.Verifying && cmd.name != "stop" {
		message := tr("Verify this computer in the KiteHop app.", "请在 KiteHop 应用内验证这台电脑。")
		if st.NoVerifier {
			message = tr("No other paired device can verify this computer.", "没有可用于验证这台电脑的其他已配对设备。")
		}
		if cmd.name == "chats" {
			// The desktop shell uses this read-only command to start the service.
			// Report an empty list while keeping every content route locked.
			fmt.Fprintln(os.Stderr, message)
			return nil
		}
		return errors.New(message)
	}
	if !c.hasChats && (cmd.chat != "" || cmd.name == "chats" || cmd.name == "chat") {
		return problem("version")
	}
	if c.hasChats && cmd.name != "stop" {
		if cmd.name == "chat" && (cmd.op == "create" || cmd.op == "join") {
			warnFallback(st)
			return c.newChat(ctx, cmd)
		}
		all, err := c.chats(ctx)
		if err != nil {
			return err
		}
		if cmd.name == "chats" {
			for _, chat := range all {
				if err := showChat(chat); err != nil {
					return err
				}
			}
			return nil
		}
		chat, err := selectChat(all, cmd.chat)
		if err != nil {
			return err
		}
		// Pin even an implicit single chat. A second window might create
		// another one while a pairing prompt is waiting for an answer.
		c.chat, c.explicit = chat.ID, cmd.chat != ""
		if cmd.name == "chat" {
			return c.editChat(ctx, cmd, chat)
		}
		if chat.Dissolved {
			cmd.dissolved = true
			switch cmd.name {
			case "", "devices", "log", "copy", "save":
				cmd.follow = false // Local history cannot receive new messages.
			default:
				return problem("read_only")
			}
		}
		st, err = c.chatStatus(ctx, chat)
		if err != nil {
			return err
		}
		cmd.label = chat.Name
		cmd.primary = chat.Primary
	}
	firstAdd := cmd.name == "add" && !st.Grouped
	if st.Removed && (cmd.name == "add" || cmd.name == "join") {
		return removedHint(st)
	}
	if cmd.name == "init" || cmd.name == "join" || cmd.name == "rejoin" && !cmd.abandon || firstAdd && !st.Pending {
		warnFallback(st)
	}
	switch cmd.name {
	case "stop":
		if st.ID != "" {
			err = c.stop(ctx)
		}
		if err == nil {
			notice(tr("Stopped.", "服务已停止。"))
		}
	case "", "devices":
		c.status(st, cmd.name == "devices", cmd.label, cmd.dissolved)
	case "init":
		err = c.action(ctx, "POST", "/init", &api.Input{Name: cmd.arg})
		if err == nil {
			notice(fmt.Sprintf(tr("Ready. Run %s to connect another device.", "已准备好。运行 %s 连接其他设备。"), c.invocation("add")))
		}
	case "connect":
		err = c.action(ctx, "POST", "/connect", &api.Input{Address: cmd.arg})
		if err == nil {
			notice(tr("Address saved.", "地址已保存。"))
		}
	case "add", "join", "rejoin":
		if cmd.name == "add" && cmd.history != "" && !cmd.primary {
			return problem("input")
		}
		err = c.pair(ctx, cmd, st)
	case "send":
		err = c.action(ctx, "POST", "/messages", &api.Input{Text: cmd.arg})
		if err == nil {
			notice(tr("Sent.", "已发送。"))
			if st.Offline {
				hint()
			}
		}
	case "log", "copy":
		err = c.log(ctx, cmd)
	case "send-file", "fetch", "save":
		err = c.file(ctx, cmd, st)
		if errors.Is(err, problem("expired")) {
			return problem("file_expired")
		}
	case "delete":
		err = c.action(ctx, "DELETE", "/messages/"+cmd.arg, nil)
		if err == nil {
			notice(tr("Deleted.", "已删除。"))
		}
	case "remove":
		err = c.remove(ctx, st, cmd.arg)
	}
	return err
}

func piped() bool {
	st, err := os.Stdin.Stat()
	return err == nil && (st.Mode()&os.ModeNamedPipe != 0 || st.Mode().IsRegular())
}

func readText(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, record.MaxTextSize+1))
	if err != nil {
		return "", problem("input")
	}
	if len(b) > record.MaxTextSize {
		// Preserve an exact size for ordinary files and short overflow, but
		// don't consume an unbounded pipe just to report a byte count.
		if f, ok := r.(*os.File); ok {
			if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
				if pos, err := f.Seek(0, io.SeekCurrent); err == nil && pos <= info.Size() {
					return "", tooLarge(int64(len(b)) + info.Size() - pos)
				}
			}
		}
		n, err := io.CopyN(io.Discard, r, 64<<10)
		if err == nil {
			return "", fmt.Errorf(tr("Text exceeds %d bytes (at least %d received). Split it into smaller messages.", "文字超过 %d 字节，已收到至少 %d 字节。请分条发送。"), record.MaxTextSize, int64(len(b))+n)
		}
		if !errors.Is(err, io.EOF) {
			return "", problem("input")
		}
		return "", tooLarge(int64(len(b)) + n)
	}
	if !utf8.Valid(b) {
		return "", problem("text")
	}
	return string(b), nil
}

func tooLarge(n int64) error {
	return fmt.Errorf(tr("Text limit: %d bytes. Received %d bytes. Split it into smaller messages.", "单条文字上限为 %d 字节，实际为 %d 字节。请分条发送。"), record.MaxTextSize, n)
}
