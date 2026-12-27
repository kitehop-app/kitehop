package node_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitehop-app/kitehop/internal/manifest"
	"github.com/kitehop-app/kitehop/internal/store"
)

// Forward the original TLS streams without terminating them. A per-connection
// ceiling can halt a file in mid-block while leaving the sync session alone.
// Stop joins both directions and returns all bytes forwarded to the receiver.
func fileRelay(t *testing.T, target string, ceiling int64) (string, <-chan struct{}, func() int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	paused := make(chan struct{}, 1)
	var total atomic.Int64
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			dst, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer dst.Close()
				src, err := new(net.Dialer).DialContext(ctx, "tcp", target)
				if err != nil {
					return
				}
				defer src.Close()
				stop := context.AfterFunc(ctx, func() { src.Close(); dst.Close() })
				defer stop()
				wg.Go(func() {
					io.Copy(src, dst)
					src.Close()
				})
				n, err := io.CopyN(dst, src, ceiling)
				total.Add(n)
				if err == nil {
					select {
					case paused <- struct{}{}:
					case <-ctx.Done():
					}
					<-ctx.Done()
				}
			})
		}
	})
	stop := sync.OnceValue(func() int64 {
		cancel()
		l.Close()
		wg.Wait()
		return total.Load()
	})
	t.Cleanup(func() { stop() })
	return l.Addr().String(), paused, stop
}

func TestFileResumeAfterReceiverRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ca, cb := config(t), config(t)
	a, b := start(t, ca), start(t, cb)
	_, err := a.CreateGroup(ctx, "A")
	check(t, err)
	check(t, a.OpenWindow(ctx))

	// The first block is full. Allow room for TLS, framing and part of
	// the short second block, never enough for the entire attachment.
	const first = manifest.BlockSize
	const tail = 1<<20 + 17
	address, paused, stop := fileRelay(t, a.Addr(), first+(512<<10))
	check(t, b.Join(ctx, address, "B", ca.PairUI.(*prompts)))
	content := append(bytes.Repeat([]byte{12}, first), bytes.Repeat([]byte{37}, tail)...)
	id, err := a.SendFile(ctx, bytes.NewReader(content), "resume.bin", "", nil)
	check(t, err)
	select {
	case <-paused:
	case <-ctx.Done():
		t.Fatal("transfer never reached the second block")
	}
	check(t, b.Stop())
	stop()

	// Reopen offline using the same local keys and database. The partial
	// second block must neither count as progress nor be readable.
	b = start(t, cb)
	files, _, err := b.Files(ctx)
	check(t, err)
	if len(files) != 1 || files[0].ID != id || files[0].Complete || !files[0].HasManifest ||
		files[0].Saved != first || files[0].Next != 1 {
		t.Fatalf("unexpected durable progress: %+v", files)
	}
	if _, err := b.FilePart(ctx, id, new(uint32)); !errors.Is(err, store.ErrFileUnavailable) {
		t.Fatalf("incomplete file was available: %v", err)
	}

	address, _, finish := fileRelay(t, a.Addr(), 1<<62)
	check(t, b.SetManual([]string{address}))
	wait(t, "resumed attachment", func() bool {
		files, _, err := b.Files(ctx)
		check(t, err)
		return len(files) == 1 && files[0].ID == id && files[0].Complete
	})
	// Even counting the two handshakes and all sync traffic, the receiver
	// cannot have downloaded a second copy of block zero.
	n := finish()
	t.Logf("saved before restart: %d, missing: %d, total received after restart: %d bytes", first, tail, n)
	if n < tail || n >= first {
		t.Fatalf("received %d bytes to resume a %d-byte tail", n, tail)
	}
	raw, err := b.FilePart(ctx, id, nil)
	check(t, err)
	m, err := manifest.Parse(raw, files[0].Hash)
	check(t, err)
	if m.Size() != uint64(len(content)) || m.Blocks() != 2 {
		t.Fatal("unexpected manifest after restart")
	}
	for i := range m.Blocks() {
		data, err := b.FilePart(ctx, id, &i)
		check(t, err)
		check(t, m.VerifyBlock(i, data))
		from := int(i) * first
		if !bytes.Equal(data, content[from:min(from+first, len(content))]) {
			t.Fatalf("block %d differs from the source", i)
		}
	}
}
