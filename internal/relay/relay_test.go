package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func TestOfferExpiryAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New()
		defer h.Close()
		r := h.Attach(t.Context(), [32]byte{1}, nil)
		offer := func(seq uint64, want pb.Clipboard_Kind) {
			t.Helper()
			reply, err := r.Receive(&pb.Clipboard{Sequence: seq, Kind: pb.Clipboard_TEXT, Data: []byte("one shot")})
			if err != nil || reply.GetKind() != want || reply.Sequence != seq || len(reply.Data) != 0 {
				t.Fatalf("offer %d: reply %v, err %v", seq, reply, err)
			}
		}
		for i := 1; i <= maxPending; i++ {
			offer(uint64(i), pb.Clipboard_STORED)
		}
		offer(maxPending+1, pb.Clipboard_BUSY)
		p := h.Pending()
		if len(p) != maxPending || p[0].Size != 8 || !p[0].Expires.Equal(time.Now().Add(time.Minute)) {
			t.Fatal(p)
		}
		if err := h.Dismiss(p[1].ID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.Take(p[1].ID); err != ErrExpired {
			t.Fatal(err)
		}
		time.Sleep(lifetime - time.Nanosecond)
		offer(maxPending+2, pb.Clipboard_STORED)
		if len(h.Pending()) != maxPending {
			t.Fatal("expired early")
		}
		<-h.Changes()
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		select {
		case <-h.Changes():
		default:
			t.Fatal("missing expiration signal")
		}
		if _, err := h.Take(p[0].ID); err != ErrExpired || len(h.Pending()) != 1 {
			t.Fatal("expired offer survived")
		}
		if _, err := r.Receive(&pb.Clipboard{Sequence: 1, Kind: pb.Clipboard_TEXT, Data: []byte("replay")}); err != wire.Protocol {
			t.Fatal(err)
		}
	})
}

func TestRouteReplacementAndRevocation(t *testing.T) {
	h := New()
	peer := [32]byte{7}
	first := h.Attach(t.Context(), peer, nil)
	receive := func(r *Route) [16]byte {
		t.Helper()
		p, err := r.Receive(&pb.Clipboard{Sequence: 1, Kind: pb.Clipboard_TEXT, Data: []byte("test")})
		if err != nil || p.GetKind() != pb.Clipboard_STORED {
			t.Fatal(p, err)
		}
		return h.Pending()[0].ID
	}
	one := receive(first)
	ctx, cancel := context.WithCancel(t.Context())
	second := h.Attach(ctx, peer, nil)
	first.Close()
	if len(h.Peers()) != 1 {
		t.Fatal("stale close removed replacement")
	}
	if _, err := h.Take(one); err != ErrExpired {
		t.Fatal(err)
	}
	two := receive(second)
	cancel() // cleanup callback has not run
	if _, err := h.Take(two); err != ErrExpired || len(h.Peers()) != 0 {
		t.Fatal("canceled route still usable")
	}
	third := h.Attach(t.Context(), peer, nil)
	three := receive(third)
	h.Close()
	if _, err := h.Take(three); err != ErrExpired || len(h.Peers()) != 0 {
		t.Fatal("closed hub retained offer")
	}
	if err := h.Send(t.Context(), peer, Text, []byte("offline")); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestDispatchAndLateReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New()
		defer h.Close()
		peer := [32]byte{3}
		out := make(chan *pb.Clipboard, 1)
		r := h.Attach(t.Context(), peer, func(_ context.Context, c *pb.Clipboard) error { out <- c; return nil })
		send := func() error { return h.Send(t.Context(), peer, Text, []byte("relay")) }
		done := make(chan error, 1)
		go func() { done <- send() }()
		first := <-out
		if err := send(); err != ErrBusy {
			t.Fatal(err)
		}
		if err := <-done; err != ErrUnconfirmed {
			t.Fatal(err)
		}
		go func() { done <- send() }()
		second := <-out
		if _, err := r.Receive(&pb.Clipboard{Sequence: first.Sequence, Kind: pb.Clipboard_STORED}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Receive(&pb.Clipboard{Sequence: second.Sequence, Kind: pb.Clipboard_BUSY}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != ErrBusy {
			t.Fatal("stale receipt confirmed a new offer", err)
		}
		go func() { done <- send() }()
		<-out
		r.Close()
		if err := <-done; err != ErrUnconfirmed {
			t.Fatal(err)
		}
		if len(out) != 0 {
			t.Fatal("automatic retry")
		}
	})
}

func TestContentBounds(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	valid := buf.Bytes()
	huge := bytes.Clone(valid)
	binary.BigEndian.PutUint32(huge[16:], 8192)
	binary.BigEndian.PutUint32(huge[20:], 8192)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	for _, tc := range []struct {
		kind Kind
		data []byte
		want error
	}{
		{Text, []byte("中英文\n"), nil},
		{Text, nil, ErrInvalid},
		{Text, []byte{0xff}, ErrInvalid},
		{Text, []byte{'a', 0}, ErrInvalid},
		{Text, bytes.Repeat([]byte("x"), MaxText), nil},
		{Text, make([]byte, MaxText+1), ErrTooLarge},
		{PNG, make([]byte, MaxPNG+1), ErrTooLarge},
		{PNG, valid, nil},
		{PNG, valid[:len(valid)-1], ErrInvalid},
		{PNG, huge, ErrTooLarge},
		{Kind("html"), []byte("<b>"), ErrInvalid},
	} {
		if _, err := check(tc.kind, tc.data); !errors.Is(err, tc.want) {
			t.Errorf("%s length=%d: %v, expected %v", tc.kind, len(tc.data), err, tc.want)
		}
	}
}

func TestBlockedWriterReleasedOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New()
		peer := [32]byte{8}
		entered := make(chan struct{})
		h.Attach(t.Context(), peer, func(ctx context.Context, _ *pb.Clipboard) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		})
		done := make(chan error, 1)
		go func() { done <- h.Send(t.Context(), peer, Text, []byte("blocked")) }()
		<-entered
		start := time.Now()
		h.Close()
		if err := <-done; err != ErrUnavailable || time.Since(start) != 0 {
			t.Fatal("shutdown waited for delivery deadline", err)
		}
	})
}
