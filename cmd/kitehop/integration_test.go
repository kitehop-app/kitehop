package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/record"
)

// Exercise the installed command boundary, including the detached service,
// real sockets, encrypted database and a credential store unique to this build.
type computer struct {
	bin, dir string
	env      []string
}

func newComputer(t *testing.T, bin string) computer {
	t.Helper()
	// Keep well below the platform sockaddr_un path limit.
	dir, err := os.MkdirTemp("", "kh-")
	if err != nil {
		t.Fatal(err)
	}
	c := computer{bin, dir, []string{"LC_ALL=C", "KITEHOP_DIR=" + dir, "KITEHOP_LISTEN=127.0.0.1:0", "KITEHOP_NO_DISCOVERY=1", "KITEHOP_TEST_FALLBACK=1"}}
	t.Cleanup(func() {
		if _, err := c.exec("", "stop"); err != nil {
			t.Errorf("stop: %v", err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return c
}

func (c computer) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Env = append(os.Environ(), c.env...)
	return cmd
}

func (c computer) exec(in string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := c.command(ctx, args...)
	if in != "" {
		cmd.Stdin = strings.NewReader(in)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return string(b), fmt.Errorf("%w: %s", err, stderr.String())
	}
	return string(b), nil
}

func (c computer) call(t *testing.T, in string, args ...string) string {
	t.Helper()
	out, err := c.exec(in, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out
}

func (c computer) status(t *testing.T) api.Status {
	t.Helper()
	cl := local(c.dir)
	defer cl.http.CloseIdleConnections()
	var st api.Status
	if err := cl.json(t.Context(), "GET", "/status", nil, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func eventually(t *testing.T, desc string, check func() bool) {
	t.Helper()
	until := time.Now().Add(12 * time.Second)
	for !check() {
		if time.Now().After(until) {
			t.Fatalf("timed out: %s", desc)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}
	mu    sync.Mutex
	buf   bytes.Buffer
}

func (p *process) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.Write(b)
}
func (p *process) text() string { p.mu.Lock(); defer p.mu.Unlock(); return p.buf.String() }
func (p *process) expect(t *testing.T, s string) {
	t.Helper()
	eventually(t, s, func() bool {
		if strings.Contains(p.text(), s) {
			return true
		}
		select {
		case <-p.done:
			if !strings.Contains(p.text(), s) {
				t.Fatalf("exited before %q: %s", s, p.text())
			}
		default:
		}
		return false
	})
}
func (p *process) enter(t *testing.T, line string) {
	t.Helper()
	if _, err := fmt.Fprintln(p.stdin, line); err != nil {
		t.Fatal(err)
	}
}
func (p *process) wait(t *testing.T, code int) {
	t.Helper()
	select {
	case <-p.done:
		if p.cmd.ProcessState.ExitCode() != code {
			t.Fatalf("expected exit %d, got %v: %s", code, p.cmd.ProcessState, p.text())
		}
	case <-time.After(12 * time.Second):
		t.Fatalf("still running: %s", p.text())
	}
}
func (c computer) start(t *testing.T, args ...string) *process {
	t.Helper()
	cmd := c.command(t.Context(), args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &process{cmd: cmd, stdin: in, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = p, p
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { in.Close(); cmd.Process.Kill(); <-p.done })
	return p
}

func TestJoinCommands(t *testing.T) {
	var out strings.Builder
	showJoinCommands(&out, []netip.AddrPort{netip.MustParseAddrPort("192.0.2.5:49152"), netip.MustParseAddrPort("[fd00::3]:49152")})
	for _, want := range []string{"kitehop join 192.0.2.5:49152\n", "kitehop join \"[fd00::3]:49152\"\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}

func TestPairingHint(t *testing.T) {
	previous := zh
	defer func() { zh = previous }()
	for _, test := range []struct {
		cmd     command
		pending bool
		en, cn  string
	}{
		{command{name: "add"}, false, "window open", "保持此窗口打开"},
		{command{name: "join"}, false, "Ctrl+C", "Ctrl+C"},
		{command{name: "join", arg: "desk.local"}, false, "firewall", "防火墙"},
		{command{name: "join", arg: "desk.local"}, true, "pairing result", "配对结果"},
		{command{name: "rejoin"}, false, "kitehop rejoin", "kitehop rejoin"},
		{command{name: "rejoin"}, true, "pairing result", "配对结果"},
	} {
		for _, useZH := range []bool{false, true} {
			zh = useZH
			got := pairingHint(test.cmd, test.pending)
			if !strings.Contains(got, tr(test.en, test.cn)) || strings.Contains(got, "kitehop connect") ||
				strings.Contains(got, "No other device found") || strings.Contains(got, "没找到") ||
				test.pending && strings.Contains(got, "kitehop ") {
				t.Fatal(got)
			}
		}
	}
}

func TestFullIDFlag(t *testing.T) {
	cmd, ok := parse([]string{"--chat", "abcde123", "log", "-n", "2", "--full-id", "-f"})
	if !ok || !cmd.fullID || cmd.chat != "abcde123" || cmd.n != 2 || !cmd.follow {
		t.Fatalf("full ID log flags: %+v", cmd)
	}
	for _, args := range [][]string{
		{"log", "--archived", "--full-id"}, {"log", "--full-id", "--archived"}, {"copy", "--full-id"},
	} {
		if _, ok := parse(args); ok {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestRejoinCommands(t *testing.T) {
	for _, args := range [][]string{
		{"rejoin", "--unknown"}, {"rejoin", "--abandon", "desk.local"},
		{"log", "--archived", "-f"}, {"log", "-n", "1", "--archived"}, {"copy", "--archived"},
	} {
		if _, ok := parse(args); ok {
			t.Fatalf("accepted %v", args)
		}
	}
	resume, ok := parse([]string{"rejoin"})
	if !ok || resume.abandon || resume.arg != "" {
		t.Fatal(resume)
	}
	abandon, ok := parse([]string{"rejoin", "--abandon"})
	if !ok || !abandon.abandon || abandon.arg != "" {
		t.Fatal(abandon)
	}
	st := api.Status{Removed: true, RejoinToken: "test-token"}
	if _, err := rejoinQuestion(st, abandon); err != problem("rejoin_none") {
		t.Fatal(err)
	}
	st.RejoinPending = true
	if _, err := rejoinQuestion(st, command{name: "rejoin", arg: "desk.local"}); err != problem("rejoin_pending") {
		t.Fatal(err)
	}
	previous := zh
	defer func() { zh = previous }()
	for _, useZH := range []bool{false, true} {
		zh = useZH
		q, err := rejoinQuestion(st, resume)
		if err != nil || !strings.Contains(q, tr("previous pairing", "上次的重新配对")) || !strings.Contains(q, tr("read-only", "只能在本机查看")) {
			t.Fatal(q, err)
		}
		q, err = rejoinQuestion(st, abandon)
		if err != nil || !strings.Contains(q, "kitehop devices") || !strings.Contains(q, "[y/n]") {
			t.Fatal(q, err)
		}
	}
}

func TestOversizedPipeStopsReading(t *testing.T) {
	input := strings.NewReader(strings.Repeat("a", 2*record.MaxTextSize))
	if _, err := readText(input); err == nil || input.Len() == 0 || !strings.Contains(err.Error(), "1048576") {
		t.Fatal("expected bounded input and a size warning", err)
	}
}

func TestOversizedFileUsesRemainingSize(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "text")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(2*record.MaxTextSize + 10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(10, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := readText(f); err == nil || !strings.Contains(err.Error(), "2097152") {
		t.Fatal(err)
	}
	if pos, err := f.Seek(0, io.SeekCurrent); err != nil || pos != 10+record.MaxTextSize+1 {
		t.Fatal(pos, err)
	}
}

func TestCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kitehop.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags", "kitehop_testkeys", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	a, b := newComputer(t, bin), newComputer(t, bin)
	t.Run("startup failure", func(t *testing.T) {
		c := newComputer(t, bin)
		lock, err := serviceLock(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		// Prevent initialization without depending on OS credentials.
		if err := os.Mkdir(filepath.Join(c.dir, "local", "store.db.lock"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"run"}, {}} {
			out, err := c.exec("", args...)
			if err == nil || out != "" || !strings.Contains(err.Error(), "Can't lock the new database") || strings.Contains(err.Error(), c.dir) {
				t.Fatalf("%v: %q, %v", args, out, err)
			}
		}
	})
	for _, locale := range []string{"C", "zh_CN.UTF-8"} {
		localized := a
		localized.env = append(localized.env, "LC_ALL="+locale)
		help := localized.call(t, "", "--help")
		// The product name is allowed in descriptions. Pairing still starts
		// with add and must not expose a separate initialization step.
		term := "device group"
		if locale == "zh_CN.UTF-8" {
			term = "设备组"
		}
		rest := strings.ReplaceAll(help, term, "")
		if !strings.Contains(help, term) || strings.Contains(rest, "组") || strings.Contains(rest, "group") ||
			strings.Contains(help, "init") || !strings.Contains(help, "kitehop add") || !strings.Contains(help, "kitehop chat create") {
			t.Fatal(help)
		}
		if !strings.Contains(help, "kitehop rejoin") || !strings.Contains(help, "kitehop log --archived") || !strings.Contains(help, "--full-id") {
			t.Fatal(help)
		}
	}
	if v := a.call(t, "", "version"); !strings.HasPrefix(v, "kitehop ") {
		t.Fatal(v)
	}
	a.call(t, "", "stop")
	if _, err := os.Stat(filepath.Join(a.dir, "local")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("version or stop created local state", err)
	}
	bad := a.start(t, "log", "-n", "bad")
	bad.wait(t, 2)
	if _, err := os.Lstat(socket(a.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("usage started service: %v", err)
	}

	// A burst of independent clients races the first startup.
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			out, err := a.exec("")
			if err != nil || !strings.Contains(out, "this device only") {
				t.Errorf("cold start: %q %v", out, err)
			}
		})
	}
	group.Wait()
	if runtime.GOOS != "windows" {
		info, err := os.Lstat(socket(a.dir))
		if err != nil || info.Mode() != os.ModeSocket|0600 {
			t.Fatalf("socket permissions: %v %v", info, err)
		}
	}
	// A fresh device can go straight to add; explicit setup remains supported.
	legacy := newComputer(t, bin)
	init := legacy.start(t, "init", "--name", "Desk")
	init.wait(t, 0)
	if strings.Count(init.text(), "unencrypted") != 1 {
		t.Fatal(init.text())
	}
	if legacy.status(t).Name != "Desk" {
		t.Fatal("explicit device name lost")
	}
	legacy.call(t, "", "stop")
	initial := a.status(t)
	if _, err := a.exec("invalid\n", "add"); err == nil || a.status(t).Grouped {
		t.Fatal("EOF while choosing history changed the local identity")
	}
	addr := initial.Address
	ctl := local(a.dir)
	defer ctl.http.CloseIdleConnections()
	if err := ctl.prepareAdd(t.Context(), api.Status{Pending: true}); err != problem("pending") || a.status(t).Grouped {
		t.Fatal("setup replaced a pending pairing", err)
	}
	// A wrong code must terminate both commands without enabling confirmation.
	old := a.start(t, "add")
	old.expect(t, "Share available history")
	old.enter(t, "n")
	old.expect(t, "Waiting")
	if !a.status(t).Grouped || strings.Count(old.text(), "unencrypted") != 1 {
		t.Fatal(old.text())
	}
	if err := ctl.prepareAdd(t.Context(), initial); err != nil {
		t.Fatal("setup failed after concurrent add", err)
	}
	second := a.start(t, "add", "--history", "all")
	second.wait(t, 1)
	if !strings.Contains(second.text(), "Pairing is already in progress") {
		t.Fatal(second.text())
	}
	fresh := b.start(t, "join", addr)
	fresh.expect(t, "Connecting to the specified address")
	fresh.expect(t, "Pairing code:")
	digits := regexp.MustCompile(`[0-9]{6}`).FindString(fresh.text())
	if digits == "" {
		t.Fatal(fresh.text())
	}
	wrong := "000000"
	if wrong == digits {
		wrong = "111111"
	}
	old.enter(t, wrong)
	old.wait(t, 1)
	fresh.wait(t, 1)
	if !strings.Contains(old.text(), "Do not confirm") || strings.Contains(fresh.text(), "[y/n]") {
		t.Fatalf("%s / %s", old.text(), fresh.text())
	}

	// While join is waiting for discovery, another command can supply a
	// target. Explicit refusal must not create a member on either side.
	cn := b
	cn.env = append(cn.env, "LC_ALL=zh_CN.UTF-8")
	old = a.start(t, "add", "--history", "all")
	old.expect(t, "Waiting")
	fresh = cn.start(t, "join")
	fresh.expect(t, "正在查找旧设备")
	b.call(t, "", "connect", addr)
	fresh.expect(t, "配对数字：")
	old.enter(t, regexp.MustCompile(`[0-9]{6}`).FindString(fresh.text()))
	fresh.expect(t, "旧设备是否显示数字一致？")
	fresh.enter(t, "n")
	fresh.wait(t, 1)
	old.wait(t, 1)
	if b.status(t).Grouped || len(a.status(t).Devices) != 1 {
		t.Fatal("declined pairing created a member")
	}

	old = a.start(t, "add", "--history", "all")
	old.expect(t, "Waiting")
	fresh = b.start(t, "join", addr)
	fresh.expect(t, "Pairing code:")
	old.expect(t, "Enter the 6 digits")
	if strings.Contains(fresh.text(), "[y/n]") || strings.Count(fresh.text(), "unencrypted") != 1 {
		t.Fatal(fresh.text())
	}
	old.enter(t, regexp.MustCompile(`[0-9]{6}`).FindString(fresh.text()))
	fresh.expect(t, "Does the old device say the digits match?")
	old.expect(t, "Digits match")
	fresh.enter(t, "")
	fresh.expect(t, "Enter y or n")
	fresh.enter(t, "y")
	fresh.wait(t, 0)
	old.wait(t, 0)
	if !strings.Contains(fresh.text(), "Connected to "+safe(a.status(t).Name)) {
		t.Fatal(fresh.text())
	}
	bID := short(b.status(t).ID)
	if out := a.call(t, "", "devices"); !strings.Contains(out, bID) {
		t.Fatal(out)
	}
	b.call(t, "", "connect", addr)
	b.call(t, "", "stop")
	a.call(t, "", "send", "first")
	b.call(t, "")
	if saved := b.status(t).Saved; len(saved) != 1 || saved[0] != addr {
		t.Fatalf("addresses: %v", saved)
	}
	eventually(t, "reconnect without discovery", func() bool { s, _ := b.exec("", "copy"); return s == "first" })
	follow := b.start(t, "log", "-n", "1", "-f")
	follow.expect(t, "first")
	text := "last\n\x1b[31m红\r\t\x00\u202e\n"
	a.call(t, "second", "send")
	follow.expect(t, "second")
	if out := a.call(t, text); out != "" {
		t.Fatalf("pipe stdout: %q", out)
	}
	follow.expect(t, `last\n\x1b[31m红\r\t\x00\u202e\n`)
	if out := b.call(t, "", "copy"); out != text {
		t.Fatalf("copy: %q", out)
	}
	history := b.call(t, "", "log", "-n", "2")
	if strings.Count(history, "\n") != 2 || strings.Contains(history, "\x1b") || !strings.Contains(strings.Split(history, "\n")[0], "second") {
		t.Fatalf("history: %q", history)
	}
	// Compare the receiver's full ID with the sender's original record.
	// Timestamps and escaped text must be byte-identical in both modes.
	var sent api.Event
	if err := ctl.json(t.Context(), "GET", "/messages?limit=1", nil, &sent); err != nil || sent.Message == nil || sent.Message.Text != text {
		t.Fatalf("sender's latest message: %v", err)
	}
	_, last, _ := strings.Cut(history, "\n")
	prefix, rest, ok := strings.Cut(last, "  ")
	id := sent.Message.ID
	if !ok || len(prefix) != 12 || !fullID(id) || !strings.HasPrefix(id, prefix) {
		t.Fatal("unexpected short ID")
	}
	if got := b.call(t, "", "log", "--full-id", "-n", "1"); got != id+"  "+rest {
		t.Fatalf("full ID log: %q", got)
	}
	b.call(t, "", "delete", strings.Fields(history)[0])
	eventually(t, "deletion", func() bool {
		s, err := a.exec("", "log")
		return err == nil && !strings.Contains(s, "second") && strings.Count(s, "\n") == 2
	})
	_, err := a.exec(strings.Repeat("a", record.MaxTextSize+17), "send")
	if err == nil || !strings.Contains(err.Error(), "1048576") || !strings.Contains(err.Error(), "1048593") {
		t.Fatalf("size error: %v", err)
	}
	t.Run("files", func(t *testing.T) { testFileCommands(t, a, b) })
	remove := a.start(t, "remove", bID)
	remove.expect(t, "cannot be undone")
	remove.enter(t, "n")
	remove.wait(t, 1)
	a.call(t, "y\n", "remove", bID)
	if out := a.call(t, "", "devices"); !strings.Contains(out, "removed") {
		t.Fatal(out)
	}
	b.call(t, "", "stop")
	follow.wait(t, 0)
	a.call(t, "", "stop")

	// Crash the foreground process without a chance to unlink the endpoint.
	fg := a.start(t, "run")
	fg.expect(t, "KiteHop is running")
	if err := fg.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-fg.done
	if info, err := os.Lstat(socket(a.dir)); err != nil {
		if runtime.GOOS != "windows" || !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	} else if info.Mode().Type() != os.ModeSocket {
		t.Fatalf("stale endpoint is not a socket: %v", info)
	}
	for i := range 6 {
		group.Go(func() {
			if _, err := a.exec("", "send", fmt.Sprintf("parallel-%d", i)); err != nil {
				t.Errorf("parallel send: %v", err)
			}
		})
	}
	group.Wait()
	all := a.call(t, "", "log")
	if strings.Count(all, "parallel-") != 6 || !strings.Contains(all, "first") || !strings.Contains(all, "last") || strings.Contains(all, "second") {
		t.Fatalf("restart: %q", all)
	}
	a.call(t, "", "stop")
	t.Run("rejoin", func(t *testing.T) { testRejoin(t, bin) })
	t.Run("pending rejoin", func(t *testing.T) { testPendingRejoin(t, bin) })
	t.Run("chats", func(t *testing.T) { testChats(t, bin) })
	t.Run("chat departures", func(t *testing.T) { testChatDepartures(t, bin) })
	t.Run("implicit chat", func(t *testing.T) { testImplicitChat(t, bin) })
}

func testRejoin(t *testing.T, bin string) {
	d, c := newComputer(t, bin), newComputer(t, bin)
	d.call(t, "", "init", "--name", "Desk")
	addr := d.status(t).Address
	pair := func(name, answer string, exit int) {
		t.Helper()
		old := d.start(t, "add", "--history", "all")
		old.expect(t, "Waiting")
		fresh := c.start(t, name, addr)
		if name == "rejoin" {
			fresh.expect(t, "Continue? [y/n]")
			if !strings.Contains(fresh.text(), "read-only on this computer") || strings.Contains(fresh.text(), "Pairing code:") {
				t.Fatal(fresh.text())
			}
			fresh.enter(t, "y")
		}
		fresh.expect(t, "Pairing code:")
		old.expect(t, "Enter the 6 digits")
		old.enter(t, regexp.MustCompile(`[0-9]{6}`).FindString(fresh.text()))
		fresh.expect(t, "Does the old device say the digits match?")
		fresh.enter(t, answer)
		fresh.wait(t, exit)
		old.wait(t, exit)
		if name == "rejoin" && exit == 0 && (!strings.Contains(fresh.text(), "Connected to Desk.") || !strings.Contains(fresh.text(), "kitehop log --archived")) {
			t.Fatal(fresh.text())
		}
	}
	pair("join", "y", 0)
	id := c.status(t).ID
	if _, err := c.exec("y\n", "rejoin", addr); err == nil || !strings.Contains(err.Error(), "Only a removed computer") {
		t.Fatal("rejoined an active computer", err)
	}
	// No saved addresses or discovery. C has not learned about its removal yet.
	c.call(t, "", "stop")
	d.call(t, "y\n", "remove", id)
	c.call(t, "", "send", "local-only")
	d.call(t, "", "send", "from-desk")
	c.call(t, "", "connect", addr)
	eventually(t, "C removed", func() bool { return c.status(t).Removed })
	for _, op := range []string{"add", "join"} {
		if _, err := c.exec("", op); err == nil || !strings.Contains(err.Error(), "This computer was removed") || !strings.Contains(err.Error(), "kitehop rejoin") {
			t.Fatal("missing recovery guidance", op, err)
		}
	}
	before := c.call(t, "", "log")
	if !strings.Contains(before, "local-only") || strings.Contains(before, "from-desk") {
		t.Fatal(before)
	}
	cn := c
	cn.env = append(cn.env, "LC_ALL=zh_CN.UTF-8")
	status := cn.start(t, "devices")
	status.wait(t, 0)
	status.expect(t, "kitehop rejoin")
	cancel := cn.start(t, "rejoin", addr)
	cancel.expect(t, "只能在本机查看，不会同步到其他设备")
	cancel.enter(t, "")
	cancel.expect(t, "请明确输入 y 或 n")
	cancel.enter(t, "n")
	cancel.wait(t, 1)
	pair("rejoin", "n", 1)
	if st := c.status(t); !st.Removed || st.ID != id || st.RejoinPending || c.call(t, "", "log") != before || c.call(t, "", "log", "--archived") != "" {
		t.Fatal("refusal changed the identity or archived history")
	}
	delayed := c.start(t, "rejoin", addr)
	delayed.expect(t, "Continue? [y/n]")
	pair("rejoin", "y", 0)
	delayed.enter(t, "y")
	delayed.wait(t, 1)
	delayed.expect(t, "Only a removed computer")
	after := c.status(t)
	if after.ID == id || after.Removed || after.RejoinPending {
		t.Fatal("expected a new active identity")
	}
	eventually(t, "D's history arrives", func() bool { return strings.Contains(c.call(t, "", "log"), "from-desk") })
	c.call(t, "", "send", "new-message")
	eventually(t, "new messages sync", func() bool { return strings.Contains(d.call(t, "", "log"), "new-message") })
	for _, device := range []computer{c, d} {
		if got := device.call(t, "", "log"); strings.Contains(got, "local-only") {
			t.Fatal("local history escaped into sync")
		}
	}
	if _, err := c.exec("", "delete", strings.Fields(before)[0]); err == nil || !strings.Contains(err.Error(), "Message not found") {
		t.Fatal("archived message was deletable", err)
	}
	c.call(t, "", "stop")
	_, oldText, ok := strings.Cut(before, "  ")
	if !ok || c.call(t, "", "log", "--archived") != oldText || c.status(t).ID != after.ID || c.call(t, "", "copy") != "new-message" {
		t.Fatal("archive or active history changed across restart")
	}
	// A pre-marker installation may already have changed identity. The
	// desktop's cold start command must still work without listing any data.
	c.call(t, "", "stop")
	if err := os.Remove(filepath.Join(c.dir, "local", "installation.json")); err != nil {
		t.Fatal(err)
	}
	if got := c.call(t, "", "chats"); got != "" || !c.status(t).Verifying {
		t.Fatal("the desktop cannot start in verification mode")
	}
	if out, err := c.exec("", "log"); err == nil || out != "" {
		t.Fatal("history available before verification")
	}
}

// Run the command against a local service with an unresolved attempt. No
// second pairing or code prompt is allowed while resuming that attempt.
func testPendingRejoin(t *testing.T, bin string) {
	c := newComputer(t, bin)
	lock, err := serviceLock(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ln, err := listen(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	actions := make(chan string, 10)
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := json.NewEncoder(w)
		if r.Method == "GET" && r.URL.Path == "/status" {
			out.Encode(api.Status{ID: "old", Version: "dev", Grouped: true, Removed: true, RejoinPending: true, RejoinToken: "previous"})
			return
		}
		var in api.Input
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in != (api.Input{Prompt: "previous", Answer: "y"}) {
			http.Error(w, "invalid request", 400)
			t.Error("missing or incorrect consent")
			return
		}
		actions <- r.URL.Path
		switch r.URL.Path {
		case "/rejoin":
			out.Encode(api.Event{Type: "waiting"})
			out.Encode(api.Event{Type: "joined", Name: "Desk"})
		case "/rejoin/abandon":
			out.Encode(api.Result{})
		default:
			http.Error(w, "unexpected request", 400)
		}
	})}
	defer server.Close()
	go server.Serve(ln)
	// This older service does not advertise the conversation directory.
	// Never send a new management action or silently ignore a selector.
	c.call(t, "", "devices")
	for _, args := range [][]string{{"chats"}, {"chat", "create", "Work"}, {"--chat", "12345678", "log"}} {
		if _, err := c.exec("", args...); err == nil || !strings.Contains(err.Error(), "Service version differs") {
			t.Fatal("missing compatibility warning", args, err)
		}
	}
	for _, args := range [][]string{{"add"}, {"join"}, {"rejoin", "desk.local"}} {
		if _, err := c.exec("y\n", args...); err == nil || !strings.Contains(err.Error(), "kitehop rejoin --abandon") {
			t.Fatal("missing pending guidance", args, err)
		}
	}
	if _, err := c.exec("n\n", "rejoin", "--abandon"); err == nil || len(actions) != 0 {
		t.Fatal("unconfirmed operation reached the service", err)
	}
	p := c.start(t, "rejoin")
	p.expect(t, "Resume the previous pairing")
	p.enter(t, "y")
	p.wait(t, 0)
	p.expect(t, "Checking the previous pairing result")
	p.expect(t, "Connected to Desk.")
	if len(actions) != 1 || <-actions != "/rejoin" || strings.Contains(p.text(), "Pairing code:") {
		t.Fatal("unexpected resume", p.text())
	}
	p = c.start(t, "rejoin", "--abandon")
	p.expect(t, "Check kitehop devices")
	p.enter(t, "y")
	p.wait(t, 0)
	if len(actions) != 1 || <-actions != "/rejoin/abandon" {
		t.Fatal("unexpected abandon", p.text())
	}
}
