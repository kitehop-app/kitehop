package node_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/relay"
	"github.com/kitehop-app/kitehop/internal/transfer"
)

// Pause exactly between checking the file manifest and exporting its bytes.
type startExport struct {
	*httptest.ResponseRecorder
	beforeContents func()
}

func (w startExport) WriteHeader(code int) {
	w.ResponseRecorder.WriteHeader(code)
	w.beforeContents()
}

func TestLocalOnlyKeepsAPIAndExportsWithoutNetworking(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	src, dst := config(t), config(t)
	host := start(t, src)
	group, err := host.CreateGroup(ctx, "Source")
	check(t, err)
	check(t, host.OpenWindow(ctx))
	app, err := api.Start(ctx, dst, "test")
	check(t, err)
	t.Cleanup(func() { check(t, app.Close()) })
	n := app.Node()
	check(t, n.Join(ctx, host.Addr(), "Receiver", src.PairUI.(*prompts)))
	check(t, n.Connect(ctx, host.Addr()))
	wait(t, "connection", func() bool { return deviceOnline(host, n) })
	id, addr := n.ID(), n.Addr()
	const contents = "a local file"
	file, err := host.SendFile(ctx, strings.NewReader(contents), "note.txt", "attachment", nil)
	check(t, err)
	wait(t, "file", func() bool {
		files, _, err := n.Files(ctx)
		check(t, err)
		return len(files) == 1 && files[0].Complete
	})
	if _, err := n.SignDeparture(node.ID{}, true); err == nil {
		t.Fatal("signed an unrelated conversation")
	}
	binding := record.PairContext(group.ID, group.RootID)
	sig, err := n.SignDeparture(binding, false)
	check(t, err)
	if !host.VerifyAssociation(id, record.Departure(binding, id, false), sig) ||
		host.VerifyAssociation(id, record.Departure(binding, id, true), sig) {
		t.Fatal("wrong departure proof")
	}

	// Keep an upload in progress so an export must be able to read
	// while the old writer drains, not just before or after the switch.
	input, writer := io.Pipe()
	defer writer.Close()
	interrupted, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	upload := make(chan error, 1)
	go func() {
		_, err := n.SendFile(ctx, input, "upload.txt", "", func() {
			close(interrupted)
			select {
			case <-release:
			case <-ctx.Done():
			}
			input.CloseWithError(context.Canceled)
		})
		upload <- err
	}()
	_, err = writer.Write([]byte{1})
	check(t, err)
	target := fmt.Sprintf("/files/%x/content?device=%x", file, id)
	finish := make(chan error, 1)
	out := startExport{httptest.NewRecorder(), func() {
		go func() { finish <- n.MakeLocalOnly() }()
		select {
		case <-interrupted:
		case <-ctx.Done():
			t.Fatal("upload was not interrupted")
		}
	}}
	app.ServeHTTP(out, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
	if out.Code != http.StatusOK || out.Body.String() != contents {
		t.Fatalf("interrupted export: %d %q", out.Code, out.Body)
	}
	select {
	case <-finish:
		t.Fatal("left writer active after disbanding")
	default:
	}
	resume()
	check(t, <-finish)
	if err := <-upload; err == nil {
		t.Fatal("published an interrupted upload")
	}
	check(t, n.MakeLocalOnly())
	wait(t, "closed previous session", func() bool { return !device(host, id).Online })
	_, err = host.SendText(ctx, "later")
	check(t, err)
	verify := func(a *api.Server) {
		t.Helper()
		reader := a.Node()
		select {
		case <-a.Done():
			t.Fatal("closed the local API")
		default:
		}
		if g, ok := reader.Group(); reader.ID() != id || !ok || g != group || reader.Addr() != "" {
			t.Fatal("lost identity or kept address")
		}
		d := device(reader, host.ID())
		if !d.Current || d.Online || d.Name != "Source" {
			t.Fatal("lost local device snapshot")
		}
		st := httptest.NewRecorder()
		a.ServeHTTP(st, httptest.NewRequestWithContext(ctx, http.MethodGet, "/status", nil))
		var status api.Status
		check(t, json.Unmarshal(st.Body.Bytes(), &status))
		if !status.Grouped || len(status.Devices) != 2 || status.Address != "" {
			t.Fatal("unavailable local status")
		}
		if latest := a.Latest(ctx); latest == nil || latest.Text != "attachment" || len(history(t, reader)) != 1 {
			t.Fatal("wrong local history")
		}
		files, _, err := reader.Files(ctx)
		check(t, err)
		if len(files) != 1 || !files[0].Complete || len(files[0].Holders) != 0 {
			t.Fatal("wrong local file state")
		}
		content := httptest.NewRecorder()
		a.ServeHTTP(content, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
		if content.Code != http.StatusOK || content.Body.String() != contents {
			t.Fatal("missing local content")
		}
		_, send := reader.SendText(ctx, "blocked")
		_, remove := reader.RemoveDevice(ctx, host.ID())
		_, del := reader.Delete(ctx, file)
		_, _, offers := reader.Relay(ctx)
		for _, err := range []error{send, remove, del, offers, reader.OpenWindow(ctx), reader.FetchFile(ctx, file),
			reader.ClearFile(ctx, file), reader.Connect(ctx, host.Addr()), reader.SetManual([]string{host.Addr()}),
			reader.SendRelay(ctx, host.ID(), relay.Text, []byte("blocked"))} {
			if err == nil {
				t.Fatal("allowed a network or write operation on local history")
			}
		}
	}
	verify(app)
	if _, err := n.SignDeparture(binding, true); !errors.Is(err, net.ErrClosed) {
		t.Fatal("local history signed a departure", err)
	}
	check(t, app.Close())
	if _, err := n.SignDeparture(binding, true); !errors.Is(err, net.ErrClosed) {
		t.Fatal("closed node signed a departure", err)
	}

	// Both the previous port and a manual dial target are occupied.
	// Opening a local history must neither listen nor start dialing.
	guard, err := net.Listen("tcp", addr)
	check(t, err)
	defer guard.Close()
	dst.Listen, dst.Manual, dst.LocalOnly, dst.NoDiscovery = addr, []string{addr}, true, false
	again, err := api.Start(ctx, dst, "test")
	check(t, err)
	defer again.Close()
	check(t, guard.(*net.TCPListener).SetDeadline(time.Now().Add(150*time.Millisecond)))
	if conn, err := guard.Accept(); err == nil {
		conn.Close()
		t.Fatal("local history dialed a peer")
	} else if !os.IsTimeout(err) {
		t.Fatal(err)
	}
	verify(again)
}

func TestLocalOnlyKeepsArchiveReadersAndAccountsUntilDeletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := newChat(t)
	const content = "keep downloaded bytes charged"
	file, err := c.host.SendFile(ctx, strings.NewReader(content), "archive.txt", "old attachment", nil)
	check(t, err)
	wait(t, "download", func() bool {
		files, _, err := c.device.Files(ctx)
		check(t, err)
		return len(files) == 1 && files[0].Complete
	})
	c.revoke(t)
	_, err = c.host.Delete(ctx, file)
	checkFileCleanup(t, c.host, err)
	check(t, c.device.Rejoin(ctx, c.host.Addr(), "Receiver", c.window(t)))
	check(t, c.device.Stop())

	budget := transfer.NewBudget()
	c.deviceCfg.Downloads = budget
	c.device = start(t, c.deviceCfg)
	observer := config(t)
	observer.Downloads = budget
	other := start(t, observer)
	_, err = other.CreateGroup(ctx, "Observer")
	check(t, err)
	budget.Ready()
	used := func() uint64 {
		_, bytes, err := other.Files(ctx)
		check(t, err)
		return bytes
	}
	wait(t, "archive charge", func() bool { return used() == uint64(len(content)) })
	entered, resume := make(chan struct{}), make(chan struct{})
	read := make(chan error, 1)
	bound := c.device.Bind(ctx)
	go func() {
		read <- c.device.ArchivedHistory(bound, func(m node.Message) error {
			if m.ID != file {
				return fmt.Errorf("unexpected archived attachment")
			}
			close(entered)
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case err := <-read:
		t.Fatalf("archive unavailable: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, c.device.MakeLocalOnly())
	close(resume)
	check(t, <-read)
	select {
	case <-c.device.Changed(bound):
		t.Fatal("disbanding retired the local identity")
	default:
	}
	check(t, c.device.Stop())
	testSharedUsageDuringShutdown(t, other, uint64(len(content)))
	check(t, other.Stop())

	budget = transfer.NewBudget()
	c.deviceCfg.Downloads, c.deviceCfg.LocalOnly = budget, true
	observer.Downloads = budget
	other = start(t, observer)
	c.device = start(t, c.deviceCfg)
	budget.Ready()
	wait(t, "local history charged at startup", func() bool { return used() == uint64(len(content)) })
	if items := archived(t, c.device); len(items) != 1 || items[0].ID != file {
		t.Fatal("lost archive on restart")
	}
	names := c.device.CredentialNames()
	for name := range c.deviceCfg.Keys.(keys) {
		if !slices.Contains(names, name) {
			t.Fatal("missing credential for archived or active database")
		}
	}
	c.device.ReleaseDownloads()
	check(t, c.device.Stop())
	if used() != uint64(len(content)) {
		t.Fatal("released quota before local deletion")
	}
	check(t, os.RemoveAll(c.deviceCfg.Dir))
	c.device.ReleaseDownloads()
	c.device.ReleaseDownloads()
	if used() != 0 {
		t.Fatal("deleted history still charged")
	}
}

// This chat has no downloads of its own. Every nonzero byte it reports
// belongs to another account, so detaching early is visible to readers.
func testSharedUsageDuringShutdown(t *testing.T, n *node.Node, want uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	item, err := n.SendText(ctx, "available locally")
	check(t, err)
	g, _ := n.Group()
	id, binding := n.ID(), record.PairContext(g.ID, g.RootID)
	sig, err := n.SignDeparture(binding, false)
	check(t, err)
	hash := record.Departure(binding, id, false)
	pinned := n.Bind(ctx)
	seen, done := make(chan struct{}), make(chan error, 1)
	stopping := make(chan struct{})
	go func() {
		for {
			rows, used, err := n.Files(pinned)
			if err != nil {
				done <- err
				return
			}
			if len(rows) != 0 || used != want {
				done <- fmt.Errorf("shared usage during transition: got %d, want %d", used, want)
				return
			}
			messages, err := n.History(pinned, nil, 1)
			if err != nil {
				done <- err
				return
			}
			if len(messages) != 1 || messages[0].ID != item || !device(n, id).Current || !n.VerifyAssociation(id, hash, sig) {
				select {
				case <-stopping:
					done <- net.ErrClosed
				default:
					done <- errors.New("lost local membership or history during transition")
				}
				return
			}
			select {
			case seen <- struct{}{}:
			default:
			}
		}
	}()
	waitRead := func() {
		t.Helper()
		select {
		case <-seen:
		case err := <-done:
			t.Fatalf("reader stopped prematurely: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	waitRead()
	check(t, n.MakeLocalOnly())
	waitRead()
	// No consumer was attached. Old network and message notices must
	// have been superseded by exactly one offline snapshot.
	if len(n.Events()) != 1 || (<-n.Events()).Kind != node.Refresh {
		t.Fatal("stale event survived local transition")
	}
	close(stopping)
	check(t, n.Stop())
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatal("reader did not drain on shutdown", err)
	}
}
