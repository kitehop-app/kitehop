package pair

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/link"
)

func TestCommittedProcess(t *testing.T) {
	dir := os.Getenv("KITEHOP_PAIR_CHILD")
	if dir == "" {
		t.Skip("child process only")
	}
	h, err := home.Open(t.Context(), dir, &vault{dir: os.Getenv("KITEHOP_PAIR_TEST_KEYS")})
	must(t, err)
	defer h.Close()
	u := user()
	u.input = func(context.Context) (string, error) {
		var b [6]byte
		_, err := io.ReadFull(os.Stdin, b[:])
		return string(b[:]), err
	}
	u.onAdded = func() {
		fmt.Println("committed")
		// Freeze between the SQLite commit and the first result packet.
		select {}
	}
	o := NewServer(h, u)
	must(t, o.OpenWindow(t.Context()))
	cfg := h.Config()
	cfg.Handlers.Pair = o.Pair
	m, err := link.New(t.Context(), cfg)
	must(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	fmt.Println(l.Addr().String())
	must(t, m.Serve(t.Context(), l))
}

func TestKillAfterCommit(t *testing.T) {
	d, n := fresh(t, "old"), fresh(t, "")
	must(t, d.Close())
	d.Home = nil
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCommittedProcess$")
	cmd.Env = append(os.Environ(), "KITEHOP_PAIR_CHILD="+d.dir, "KITEHOP_PAIR_TEST_KEYS="+d.keys.dir)
	input, err := cmd.StdinPipe()
	must(t, err)
	output, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	lines := bufio.NewScanner(output)
	if !lines.Scan() {
		t.Fatal("child did not start")
	}
	addr := lines.Text()
	u := user()
	u.show = func(code string) {
		if _, err := io.WriteString(input, code); err != nil {
			t.Error("input pipe failed")
		}
	}
	u.confirm = func(context.Context) (bool, error) { return true, nil }
	done := make(chan error, 1)
	go func() { done <- Join(ctx, n.Home, addr, "new", u) }()
	if !lines.Scan() || lines.Text() != "committed" {
		t.Fatal("commit not reached")
	}
	must(t, cmd.Process.Kill())
	if cmd.Wait() == nil || cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatal("old device did not die")
	}
	if await(t, done) == nil || await(t, u.new).Status != Waiting {
		t.Fatal("lost pending state")
	}
	d.reopen(t)
	n.reopen(t)
	d.check(t, true, false, 2)
	n.check(t, false, true, 0)
	l := listen(t, handlers(d, NewServer(d.Home, u)), addr)
	must(t, Query(ctx, n.Home, u))
	if got := await(t, u.new); got != (Outcome{Status: Joined, Name: "old", Members: 2}) {
		t.Fatal("lost commit on restart")
	}
	n.reopen(t)
	n.check(t, true, false, 2)
	rows, err := d.Config().Store.Devices(ctx)
	must(t, err)
	if len(rows) != 2 || len(l.Members().Current) != 2 {
		t.Fatal("query repeated addition")
	}
}
