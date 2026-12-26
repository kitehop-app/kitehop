// Package wire transports typed packets over an authenticated byte stream.
package wire

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
	"google.golang.org/protobuf/proto"
)

const more = 1 << 31

// Code is a local failure that can be reported to the peer.
type Code pb.ErrorCode

const (
	Protocol   = Code(pb.ErrorCode_ERROR_PROTOCOL)
	Limit      = Code(pb.ErrorCode_ERROR_LIMIT)
	Timeout    = Code(pb.ErrorCode_ERROR_TIMEOUT)
	SameDevice = Code(pb.ErrorCode_ERROR_SAME_DEVICE)
	Group      = Code(pb.ErrorCode_ERROR_GROUP)
	Membership = Code(pb.ErrorCode_ERROR_MEMBERSHIP)
	Record     = Code(pb.ErrorCode_ERROR_RECORD)
	PairFailed = Code(pb.ErrorCode_ERROR_PAIR)
	Busy       = Code(pb.ErrorCode_ERROR_BUSY)
	FileFailed = Code(pb.ErrorCode_ERROR_FILE)
)

func (c Code) Error() string { return pb.ErrorCode(c).String() }

// RemoteError must never be echoed.
type RemoteError struct{ Code Code }

func (e RemoteError) Error() string { return "peer: " + e.Code.Error() }

func ioError(err error) error {
	var e net.Error
	if errors.As(err, &e) && e.Timeout() {
		return Timeout
	}
	return err
}

func readFrames(r io.Reader, fragment func(prefix []byte, last bool)) ([]byte, error) {
	var data []byte
	var head [4]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			if err == io.EOF && len(data) != 0 {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		v := binary.BigEndian.Uint32(head[:])
		n, last := int(v&^more), v&more == 0
		if n > MaxFragment || n > MaxPacket-len(data) || (!last && n == MaxPacket-len(data)) {
			return nil, Limit
		}
		if n == 0 || (!last && n != MaxFragment) {
			return nil, Protocol
		}
		start := len(data)
		if cap(data)-start < n {
			buf := make([]byte, start, min(MaxPacket, max(start+n, cap(data)*2)))
			copy(buf, data)
			data = buf
		}
		data = data[:start+n]
		if _, err := io.ReadFull(r, data[start:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if fragment != nil {
			fragment(data, last)
		}
		if last {
			return data, nil
		}
	}
}

func writeFrames(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return Protocol
	}
	if len(data) > MaxPacket {
		return Limit
	}
	var head [4]byte
	for len(data) != 0 {
		n := min(len(data), MaxFragment)
		v := uint32(n)
		if n < len(data) {
			v |= more
		}
		binary.BigEndian.PutUint32(head[:], v)
		for _, b := range [][]byte{head[:], data[:n]} {
			if written, err := w.Write(b); err != nil {
				return err
			} else if written != len(b) {
				return io.ErrShortWrite
			}
		}
		data = data[n:]
	}
	return nil
}

// Stream supports one reader and concurrent writers. A failed write poisons
// the stream so an error packet can't be inserted into a partial frame.
type Stream struct {
	conn     net.Conn
	purpose  Purpose
	timeout  time.Duration
	in, out  lists
	mu       sync.Mutex
	writeErr error
	// OnFragment runs on the reader, once per complete fragment.
	OnFragment func(first, last bool)
}

func New(conn net.Conn, purpose Purpose, timeout time.Duration) *Stream {
	if timeout <= 0 {
		timeout = ProgressTimeout
	}
	return &Stream{conn: conn, purpose: purpose, timeout: timeout}
}

type timedReader struct {
	*Stream
	idle, started bool
}

func (r *timedReader) Read(b []byte) (int, error) {
	if !r.started {
		r.started = true
		if r.idle {
			r.idle = false
			if err := r.conn.SetReadDeadline(time.Time{}); err != nil {
				return 0, err
			}
			if n, err := io.ReadFull(r.conn, b[:1]); err != nil {
				return n, err
			}
			return 1, r.conn.SetReadDeadline(time.Now().Add(r.timeout))
		}
		if err := r.conn.SetReadDeadline(time.Now().Add(r.timeout)); err != nil {
			return 0, err
		}
	}
	return r.conn.Read(b)
}

// Read allows indefinite idle time before the first byte only when idle is true.
func (s *Stream) Read(idle bool) (*pb.Packet, error) {
	return s.ReadWithProgress(idle, nil)
}

// ReadWithProgress is like Read but also exposes the unvalidated packet prefix
// after each fragment. The callback must not retain or modify the bytes.
func (s *Stream) ReadWithProgress(idle bool, progress func(prefix []byte, last bool)) (*pb.Packet, error) {
	r := &timedReader{Stream: s, idle: idle}
	data, err := readFrames(r, func(prefix []byte, last bool) {
		r.started = false
		if s.OnFragment != nil {
			s.OnFragment(len(prefix) <= MaxFragment, last)
		}
		if progress != nil {
			progress(prefix, last)
		}
	})
	if err != nil {
		if err == io.EOF && len(s.in) != 0 {
			err = io.ErrUnexpectedEOF
		}
		return nil, ioError(err)
	}
	p, err := Parse(s.purpose, data)
	if err != nil {
		return nil, err
	}
	if p.GetError() != 0 {
		return nil, RemoteError{Code(p.GetError())}
	}
	if err = s.in.acceptSize(p, len(data)); err != nil {
		return nil, err
	}
	return p, nil
}

type timedWriter struct{ *Stream }

func (w timedWriter) Write(b []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, err
	}
	return w.conn.Write(b)
}

func (s *Stream) Write(p *pb.Packet) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(p)
}

func (s *Stream) writeLocked(p *pb.Packet) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	if err := Validate(s.purpose, p); err != nil {
		return err
	}
	if proto.Size(p) > MaxPacket {
		return Limit
	}
	data, err := proto.Marshal(p)
	if err != nil {
		return Protocol
	}
	if err = s.out.acceptSize(p, len(data)); err != nil {
		return err
	}
	if p.GetError() != 0 {
		// A terminal packet closes the writer even when it succeeds.
		s.writeErr = net.ErrClosed
		if err := s.conn.SetWriteDeadline(time.Now().Add(min(CloseTimeout, s.timeout))); err != nil {
			return err
		}
		return ioError(writeFrames(s.conn, data))
	}
	s.writeErr = ioError(writeFrames(timedWriter{s}, data))
	return s.writeErr
}

// Report is best effort. Never wait behind an in-flight packet on shutdown.
func (s *Stream) Report(err error) {
	var code Code
	if !errors.As(err, &code) || !s.mu.TryLock() {
		return
	}
	defer s.mu.Unlock()
	_ = s.writeLocked(&pb.Packet{Body: &pb.Packet_Error{Error: pb.ErrorCode(code)}})
}
