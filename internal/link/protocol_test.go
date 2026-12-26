package link

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

type endpoint struct {
	*testing.T
	conn   *tls.Conn
	stream *wire.Stream
	local  *node
}

func rawClient(t *testing.T, a, b *node, p wire.Purpose) *endpoint {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", b.address, a.tlsConfig(p))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &endpoint{t, c, wire.New(c, p, 3*time.Second), a}
}

func (e *endpoint) write(p *pb.Packet) {
	e.Helper()
	if err := e.stream.Write(p); err != nil {
		e.Fatal(err)
	}
}
func (e *endpoint) read() *pb.Packet {
	e.Helper()
	p, err := e.stream.Read(false)
	if err != nil {
		e.Fatal(err)
	}
	return p
}
func (e *endpoint) wantError(code wire.Code) {
	e.Helper()
	p, err := e.stream.Read(false)
	if !errors.Is(err, wire.RemoteError{Code: code}) {
		e.Fatalf("want %v, got %v %v", code, p, err)
	}
}
func (e *endpoint) groupProof() {
	e.Helper()
	state := e.conn.ConnectionState()
	exporter, err := state.ExportKeyingMaterial(record.GroupExporterLabel, nil, 32)
	if err != nil {
		e.Fatal(err)
	}
	proof := record.GroupProof(group, [32]byte(exporter), e.local.id)
	// Read the server's first flight before writing on unbuffered transports.
	if len(e.read().GetGroupProof()) != 32 {
		e.Fatal("missing group proof")
	}
	e.write(&pb.Packet{Body: &pb.Packet_GroupProof{GroupProof: proof[:]}})
}
func (e *endpoint) align() {
	e.Helper()
	for _, p := range devicePages(e.local.snapshot().rows) {
		e.write(p)
	}
	for {
		d := e.read().GetDevices()
		if d == nil {
			e.Fatal("missing pages")
		}
		if !d.GetMore() {
			break
		}
	}
	e.write(signal(pb.Signal_SIGNAL_DEVICES_OK))
	if e.read().GetSignal() != pb.Signal_SIGNAL_DEVICES_OK {
		e.Fatal("missing device acknowledgment")
	}
}
func (e *endpoint) authorize() {
	e.Helper()
	e.groupProof()
	if e.read().GetSignal() != pb.Signal_SIGNAL_MEMBER_OK {
		e.Fatal("missing membership acknowledgment")
	}
	e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	e.align()
}

func TestClosedPairWindowAlwaysBusy(t *testing.T) {
	a, b := peers(t)
	if err := b.ApplyDevices(t.Context(), remove(t, b.cfg.Key, a.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	b.cfg.Handlers.Pair = nil
	b.listen(t)
	rawClient(t, b, b, wire.Pair).wantError(wire.SameDevice)
	for _, client := range []*node{a, newNode(t, key(t), nil)} {
		rawClient(t, client, b, wire.Pair).wantError(wire.Busy)
	}
	ungrouped := newNode(t, key(t), nil)
	ungrouped.cfg.Handlers.Pair = nil
	ungrouped.listen(t)
	rawClient(t, a, ungrouped, wire.Pair).wantError(wire.Busy)
}

func TestSaveAfterPeerClose(t *testing.T) {
	for _, purpose := range []wire.Purpose{wire.Pair, wire.Result} {
		t.Run(string(purpose), func(t *testing.T) {
			root, client := key(t), key(t)
			a := newNode(t, client, root)
			b := newNode(t, root, root, add(t, root, root), add(t, root, client))
			reply := func(ctx context.Context, s *Session) error {
				result := &pb.PairResult{Status: pb.PairStatus_PAIR_COMMITTED.Enum(), GroupId: group[:]}
				if err := s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: result}}); err != nil {
					return err
				}
				rows := devicePages(b.snapshot().rows)[0].GetDevices().Records
				for i, r := range rows {
					page := &pb.DevicePage{Records: []*pb.Record{r}, More: proto.Bool(i+1 < len(rows))}
					if err := s.Send(&pb.Packet{Body: &pb.Packet_Devices{Devices: page}}); err != nil {
						return err
					}
				}
				return nil
			}
			save := func(ctx context.Context, s *Session) error {
				var rows []*pb.Record
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case e, ok := <-s.Events:
						if !ok {
							return a.ApplyDevices(ctx, rows...)
						}
						if page := e.Packet.GetDevices(); page != nil {
							rows = append(rows, page.Records...)
						}
					}
				}
			}
			a.cfg.Handlers.Pair, a.cfg.Handlers.Result = save, save
			b.cfg.Handlers.Pair, b.cfg.Handlers.Result = reply, reply
			b.listen(t)
			if err := await(t, a.dial(t, b, purpose)); err != nil {
				t.Fatal(err)
			}
			if rows, err := a.cfg.Store.Devices(t.Context()); err != nil || len(rows) != 2 {
				t.Fatal("Dial returned before save", len(rows), err)
			}
		})
	}
}

func TestNegativeResultSaveOutlastsResponseTimer(t *testing.T) {
	a, b := peers(t)
	const progress = 200 * time.Millisecond
	a.cfg.Timeouts.Progress = progress
	b.cfg.Handlers.Result = func(ctx context.Context, s *Session) error {
		r := &pb.PairResult{Status: pb.PairStatus_PAIR_NOT_COMMITTED.Enum()}
		return s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: r}})
	}
	a.cfg.Handlers.Result = func(ctx context.Context, s *Session) error {
		select {
		case e := <-s.Events:
			if e.Packet.GetPairResult().GetStatus() != pb.PairStatus_PAIR_NOT_COMMITTED {
				return wire.Protocol
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case _, open := <-s.Events:
			if open {
				return wire.Protocol
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-time.After(2 * progress):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.listen(t)
	if err := await(t, a.dial(t, b, wire.Result)); err != nil {
		t.Fatal(err)
	}
}

func TestResultCloseBeforeDevices(t *testing.T) {
	a, b := peers(t)
	b.cfg.Handlers.Result = func(ctx context.Context, s *Session) error {
		result := &pb.PairResult{Status: pb.PairStatus_PAIR_COMMITTED.Enum(), GroupId: group[:]}
		return s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: result}})
	}
	b.listen(t)
	if err := await(t, a.dial(t, b, wire.Result)); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
}

func TestErrorHalfClose(t *testing.T) {
	for _, limit := range []string{"bytes", "time"} {
		t.Run(limit, func(t *testing.T) {
			a, b := peers(t)
			synctest.Test(t, func(t *testing.T) {
				left, right := net.Pipe()
				defer left.Close()
				defer right.Close()
				entered := make(chan *Session, 1)
				fail := make(chan struct{})
				b.cfg.Handlers.Result = func(ctx context.Context, s *Session) error {
					entered <- s
					<-fail
					return wire.Protocol
				}
				done := make(chan error, 1)
				go func() { done <- b.run(t.Context(), right, "", nil, nil) }()
				client := tls.Client(left, a.tlsConfig(wire.Result))
				if err := client.HandshakeContext(t.Context()); err != nil {
					t.Fatal(err)
				}
				s := <-entered
				e := endpoint{t, client, wire.New(client, wire.Result, 0), a}
				start := time.Now()
				if limit == "bytes" {
					// Fail while an earlier packet is still blocked on the pipe.
					sent := make(chan error, 1)
					r := &pb.PairResult{Status: pb.PairStatus_PAIR_INVALID.Enum()}
					go func() { sent <- s.Send(&pb.Packet{Body: &pb.Packet_PairResult{PairResult: r}}) }()
					synctest.Wait()
					close(fail)
					<-s.c.ctx.Done()
					if e.read().GetPairResult() == nil || <-sent != nil {
						t.Fatal("interrupted preceding packet")
					}
				} else {
					close(fail)
					// Leave less than a full drain interval for shutdown.
					time.Sleep(wire.CloseTimeout - 10*time.Millisecond)
				}
				e.wantError(wire.Protocol)
				if _, err := e.stream.Read(false); err != io.EOF {
					t.Fatal("missing close_notify:", err)
				}
				if _, err := client.Write([]byte{1}); err != nil {
					t.Fatal("no drain after error:", err)
				}
				if limit == "bytes" {
					if _, err := client.Write(make([]byte, wire.MaxDrainBytes-1)); err != nil {
						t.Fatal(err)
					}
				}
				if err := <-done; err != wire.Protocol {
					t.Fatal(err)
				}
				elapsed := time.Since(start)
				if limit == "bytes" && elapsed != 0 || limit == "time" && elapsed != wire.CloseTimeout {
					t.Fatalf("shutdown took %v", elapsed)
				}
			})
		})
	}
}

// Hold a reader's deadline update until shutdown has interrupted the read.
type delayedReadDeadline struct {
	net.Conn
	idle        bool
	held        chan struct{}
	interrupted chan struct{}
}

func (c *delayedReadDeadline) SetReadDeadline(d time.Time) error {
	if !d.IsZero() && !d.After(time.Now()) {
		err := c.Conn.SetReadDeadline(d)
		close(c.interrupted)
		return err
	}
	if d.IsZero() == c.idle {
		select {
		case <-c.held:
		default:
			close(c.held)
			<-c.interrupted
		}
	}
	return c.Conn.SetReadDeadline(d)
}

func TestErrorCloseDuringReadDeadlineUpdate(t *testing.T) {
	for _, idle := range []bool{true, false} {
		a, b := peers(t)
		synctest.Test(t, func(t *testing.T) {
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()
			conn := &delayedReadDeadline{right, idle, make(chan struct{}), make(chan struct{})}
			b.cfg.Handlers.Result = func(context.Context, *Session) error {
				<-conn.held
				return wire.Protocol
			}
			done := make(chan error, 1)
			go func() { done <- b.run(t.Context(), conn, "", nil, nil) }()
			client := tls.Client(left, a.tlsConfig(wire.Result))
			if err := client.HandshakeContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !idle {
				if _, err := client.Write([]byte{0}); err != nil {
					t.Fatal(err)
				}
			}
			e := endpoint{t, client, wire.New(client, wire.Result, 0), a}
			start := time.Now()
			e.wantError(wire.Protocol)
			if _, err := e.stream.Read(false); err != io.EOF || time.Since(start) != 0 {
				t.Fatalf("idle=%t: expected immediate close_notify, got %v after %v", idle, err, time.Since(start))
			}
			if _, err := client.Write([]byte{1}); err != nil {
				t.Fatal("no drain after error:", err)
			}
			if err := <-done; err != wire.Protocol {
				t.Fatal(err)
			}
		})
	}
}

func TestShutdownCancelsBeforeUnregister(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Progress = 250 * time.Millisecond
	entered := make(chan *Session, 1)
	finish := make(chan struct{})
	b.cfg.Handlers.Result = func(ctx context.Context, s *Session) error {
		entered <- s
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-finish:
			return nil
		}
	}
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	w := &observedWrite{Conn: right}
	done := make(chan error, 1)
	go func() { done <- b.run(t.Context(), w, "", nil, nil) }()
	client := tls.Client(left, a.tlsConfig(wire.Result))
	if err := client.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := await(t, entered)
	w.started = make(chan struct{}, 1)
	close(finish)
	// No peer reads the TLS alert. Its write must not postpone handler
	// cancellation or hold the registration for the TLS default timeout.
	await(t, w.started)
	b.mu.Lock()
	registered := b.open[s.c]
	b.mu.Unlock()
	if s.c.ctx.Err() == nil || !registered {
		t.Fatalf("during shutdown: canceled=%v, registered=%v", s.c.ctx.Err(), registered)
	}
	select {
	case err := <-done:
		if err != nil || len(b.open) != 0 {
			t.Fatal(err, len(b.open))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stuck on close_notify")
	}
}

func TestUnknownWithoutProof(t *testing.T) {
	_, b := peers(t)
	b.listen(t)
	stranger := newNode(t, key(t), nil)
	e := rawClient(t, stranger, b, wire.Sync)
	e.groupProof()
	if e.read().GetSignal() != pb.Signal_SIGNAL_NEED_ADDS {
		t.Fatal("missing proof request")
	}
	e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	e.write(devicePages(b.snapshot().rows)[0])
	e.wantError(wire.Membership)
	if len(b.entered) != 0 {
		t.Fatal("unknown device authorized")
	}
}

func TestInvalidProofKinds(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	bad := remove(t, a.cfg.Key, key(t))
	e := rawClient(t, a, b, wire.Sync)
	e.write(&pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(true), Records: []*pb.Record{bad}}}})
	e.read()
	e.wantError(wire.Record)
	stranger := newNode(t, key(t), nil)
	e = rawClient(t, stranger, b, wire.Sync)
	e.groupProof()
	e.read()
	e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	e.write(&pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(true), Records: []*pb.Record{bad}}}})
	e.wantError(wire.Record)
	if len(b.Members().Removed) != 0 {
		t.Fatal("accepted invalid proof")
	}
}

func TestMalformedTLSFrames(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	for _, tc := range []struct {
		header uint32
		code   wire.Code
	}{{0, wire.Protocol}, {0x80000001, wire.Protocol}, {65537, wire.Limit}, {0xffffffff, wire.Limit}} {
		e := rawClient(t, a, b, wire.Sync)
		e.read()
		if _, err := e.conn.Write(binary.BigEndian.AppendUint32(nil, tc.header)); err != nil {
			t.Fatal(err)
		}
		e.wantError(tc.code)
	}
	e := rawClient(t, a, b, wire.File)
	e.read()
	wrong := wire.New(e.conn, wire.Sync, time.Second)
	if err := wrong.Write(&pb.Packet{Body: &pb.Packet_Ids{Ids: &pb.IdPage{Purpose: pb.IdPurpose_IDS_FILES.Enum(), More: proto.Bool(false)}}}); err != nil {
		t.Fatal(err)
	}
	e.wantError(wire.Protocol)
}

func TestSlowInFlightPacketAndRepeatedCheck(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Progress = 200 * time.Millisecond
	// Each frame must arrive on time even though the whole transfer lasts
	// longer than the response deadline. Real sleeps can stall a single frame.
	synctest.Test(t, func(t *testing.T) {
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		go b.run(t.Context(), right, "", nil, nil)
		client := tls.Client(left, a.tlsConfig(wire.File))
		if err := client.HandshakeContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		e := &endpoint{t, client, wire.New(client, wire.File, 3*time.Second), a}
		checkInFlightPacket(t, e, b, 35*time.Millisecond)
	})
}

func TestInFlightPacketAndRepeatedCheckTCP(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Progress = 200 * time.Millisecond
	b.listen(t)
	checkInFlightPacket(t, rawClient(t, a, b, wire.File), b, 0)
}

func checkInFlightPacket(t *testing.T, e *endpoint, b *node, interval time.Duration) {
	t.Helper()
	e.authorize()
	s := await(t, b.entered)
	p := &pb.Packet{Body: &pb.Packet_FileBlock{FileBlock: bytes.Repeat([]byte{23}, 10*wire.MaxFragment)}}
	data, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; len(data) > 0; i++ {
		n := min(wire.MaxFragment, len(data))
		v := uint32(n)
		if n < len(data) {
			v |= 1 << 31
		}
		if _, err = e.conn.Write(append(binary.BigEndian.AppendUint32(nil, v), data[:n]...)); err != nil {
			t.Fatal(err)
		}
		data = data[n:]
		if i == 0 {
			s.CheckDevices()
			if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES {
				t.Fatal("missing check")
			}
			if await(t, s.events).Kind != AlignStart {
				t.Fatal("not paused")
			}
			s.CheckDevices()
		}
		if len(data) > 0 {
			time.Sleep(interval)
		}
	}
	if interval > 0 && time.Since(start) <= b.cfg.Timeouts.Progress {
		t.Fatal("transfer too fast")
	}
	if got := await(t, s.events); !proto.Equal(got.Packet, p) {
		t.Fatal("lost in-flight packet")
	}
	sent := make(chan error, 1)
	go func() { sent <- s.Send(signal(pb.Signal_SIGNAL_UNAVAILABLE)) }()
	e.align()
	if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES {
		t.Fatal("missing deferred check")
	}
	e.align()
	if e.read().GetSignal() != pb.Signal_SIGNAL_UNAVAILABLE {
		t.Fatal("business did not resume")
	}
	if err := await(t, sent); err != nil {
		t.Fatal(err)
	}
}

func TestIdleProbeTimeout(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Idle = 60 * time.Millisecond
	b.cfg.Timeouts.Progress = 120 * time.Millisecond
	b.listen(t)
	e := rawClient(t, a, b, wire.Sync)
	e.authorize()
	if e.read().GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES {
		t.Fatal("no idle probe")
	}
	for range 3 {
		e.write(signal(pb.Signal_SIGNAL_END))
		time.Sleep(20 * time.Millisecond)
	}
	e.wantError(wire.Timeout)
}

func TestStalledFrame(t *testing.T) {
	a, b := peers(t)
	b.cfg.Timeouts.Progress = 100 * time.Millisecond
	b.listen(t)
	e := rawClient(t, a, b, wire.File)
	e.authorize()
	if _, err := e.conn.Write([]byte{0, 0}); err != nil {
		t.Fatal(err)
	}
	e.wantError(wire.Timeout)
}

func TestPeriodicAndCrossedCheck(t *testing.T) {
	a, b := peers(t)
	a.cfg.Timeouts.Align = 80 * time.Millisecond
	b.listen(t)
	a.dial(t, b, wire.Sync)
	x, y := await(t, a.entered), await(t, b.entered)
	for _, s := range []*observed{x, y} {
		if await(t, s.events).Kind != AlignStart || await(t, s.events).Kind != AlignEnd {
			t.Fatal("periodic alignment")
		}
	}
	x.CheckDevices()
	y.CheckDevices()
	for _, s := range []*observed{x, y} {
		if await(t, s.events).Kind != AlignStart || await(t, s.events).Kind != AlignEnd {
			t.Fatal("crossed check")
		}
	}
}

func TestMutualRemovalUnequalProofs(t *testing.T) {
	a, b := peers(t)
	keep := make([]ID, 12000)
	for i := range keep {
		binary.BigEndian.PutUint64(keep[i][24:], uint64(i))
	}
	if err := b.ApplyDevices(t.Context(), remove(t, b.cfg.Key, a.cfg.Key, keep...)); err != nil {
		t.Fatal(err)
	}
	if err := a.ApplyDevices(t.Context(), remove(t, a.cfg.Key, b.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b.address = l.Addr().String()
	done := make(chan error, 1)
	go func() {
		raw, err := l.Accept()
		if err == nil {
			// Keep most of the large notice outside the TCP send buffer.
			raw.(*net.TCPConn).SetWriteBuffer(4096)
			err = b.run(t.Context(), raw, "", nil, nil)
		}
		done <- err
	}()
	await(t, a.dial(t, b, wire.Sync))
	await(t, done)
	for _, n := range []*node{a, b} {
		rows, err := n.cfg.Store.Devices(t.Context())
		if err != nil || len(rows) != 3 || n.Members().Removed[n.id] || len(n.open) != 0 || len(n.entered) != 0 {
			t.Fatal("mutual removal", len(rows), err)
		}
	}
}

func TestRemovalHalfClose(t *testing.T) {
	a, b := peers(t)
	if err := b.ApplyDevices(t.Context(), remove(t, b.cfg.Key, a.cfg.Key)); err != nil {
		t.Fatal(err)
	}
	b.cfg.Timeouts.Drain = 300 * time.Millisecond
	b.listen(t)
	e := rawClient(t, a, b, wire.Sync)
	if e.read().GetDevices() == nil {
		t.Fatal("missing removal")
	}
	if _, err := e.stream.Read(false); err != io.EOF {
		t.Fatal(err)
	}
	if _, err := e.conn.Write([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if !b.connected(a.id) {
		t.Fatal("connection closed before drain")
	}
	if err := e.conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return !b.connected(a.id) })
}

func TestPeerCertificateAndALPN(t *testing.T) {
	a, b := peers(t)
	b.listen(t)
	for _, protos := range [][]string{
		{"kitehop/1.12/sync", "kitehop/1.1/sync", string(wire.Sync)},
		{string(wire.Sync), "kitehop/1.2/sync"},
	} {
		cfg := a.tlsConfig(wire.Sync)
		cfg.NextProtos = protos
		conn, err := tls.Dial("tcp", b.address, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := conn.ConnectionState().NegotiatedProtocol; got != string(wire.Sync) {
			t.Fatalf("negotiated %q", got)
		}
		conn.Close()
	}
	for _, protos := range [][]string{
		nil, {"kitehop/2.0/sync"}, {"kitehop/1.2/sync"}, {string(wire.File), string(wire.Sync)},
		{"kitehop/1.2/file", string(wire.Sync)}, {"kitehop/1.x/sync", string(wire.Sync)},
	} {
		cfg := a.tlsConfig(wire.Sync)
		cfg.NextProtos = protos
		conn, err := tls.Dial("tcp", b.address, cfg)
		if err == nil {
			conn.Close()
			t.Fatal("invalid ALPN accepted")
		}
	}
	for _, tc := range []struct {
		name           string
		count          int
		usage          x509.KeyUsage
		serial         int64
		corrupt, valid bool
	}{
		{"expired", 1, x509.KeyUsageDigitalSignature, 1, false, true},
		{"zero serial", 1, x509.KeyUsageDigitalSignature, 0, false, false},
		{"missing usage", 1, x509.KeyUsageKeyEncipherment, 1, false, false},
		{"signature", 1, x509.KeyUsageDigitalSignature, 1, true, false},
		{"multiple", 2, x509.KeyUsageDigitalSignature, 1, false, false},
		{"absent", 0, 0, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := a.tlsConfig(wire.Sync)
			tpl := &x509.Certificate{SerialNumber: big.NewInt(tc.serial), KeyUsage: tc.usage, NotBefore: time.Unix(1, 0), NotAfter: time.Unix(2, 0), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}
			signer := a.cfg.Key.Signer()
			der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, signer.Public(), signer)
			if err != nil {
				t.Fatal(err)
			}
			if tc.corrupt {
				der[len(der)-1] ^= 1
			}
			cfg.Certificates = nil
			if tc.count > 0 {
				cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{der, der}[:tc.count], PrivateKey: signer}}
			}
			conn, err := tls.Dial("tcp", b.address, cfg)
			if err == nil {
				defer conn.Close()
				_, err = wire.New(conn, wire.Sync, time.Second).Read(false)
			}
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}
