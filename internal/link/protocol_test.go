package link

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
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
	e.write(&pb.Packet{Body: &pb.Packet_GroupProof{GroupProof: proof[:]}})
	if len(e.read().GetGroupProof()) != 32 {
		e.Fatal("missing group proof")
	}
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
	e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	if e.read().GetSignal() != pb.Signal_SIGNAL_MEMBER_OK {
		e.Fatal("missing membership acknowledgment")
	}
	e.align()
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
	e.write(&pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(false), Records: []*pb.Record{bad}}}})
	e.read()
	e.wantError(wire.Record)
	stranger := newNode(t, key(t), nil)
	e = rawClient(t, stranger, b, wire.Sync)
	e.groupProof()
	e.read()
	e.write(signal(pb.Signal_SIGNAL_MEMBER_OK))
	e.write(&pb.Packet{Body: &pb.Packet_Devices{Devices: &pb.DevicePage{More: proto.Bool(false), Records: []*pb.Record{bad}}}})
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
	b.listen(t)
	e := rawClient(t, a, b, wire.File)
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
		time.Sleep(35 * time.Millisecond)
	}
	if time.Since(start) <= b.cfg.Timeouts.Progress {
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
	for _, protos := range [][]string{nil, {"kitehop/2.0/sync"}, {string(wire.File), string(wire.Sync)}} {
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
