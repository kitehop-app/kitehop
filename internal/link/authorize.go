package link

import (
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

func signal(s pb.Signal) *pb.Packet { return &pb.Packet{Body: &pb.Packet_Signal{Signal: s}} }

func (c *connection) writeDevices(rows map[ID]*device) error {
	for _, p := range devicePages(rows) {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if err := c.stream.Write(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *connection) receiveDevices(first *pb.Packet, kind batchKind) error {
	var batch deviceBatch
	p := first
	for {
		if p == nil {
			var err error
			p, err = c.stream.Read(false)
			if err != nil {
				return err
			}
		}
		page := p.GetDevices()
		if page == nil {
			return wire.Protocol
		}
		if err := batch.add(c.manager, kind, page.Records); err != nil {
			return err
		}
		if !page.GetMore() {
			return c.manager.apply(c.ctx, c, batch, kind)
		}
		p = nil
	}
}

func (c *connection) notifyRemoval(d *devices) error {
	var draining atomic.Bool
	done := make(chan struct{})
	c.wg.Go(func() {
		defer close(done)
		var buf [16384]byte
		for left := wire.MaxDrainBytes; left > 0; {
			n, err := c.conn.Read(buf[:min(left, len(buf))])
			if err != nil {
				return
			}
			if draining.Load() {
				left -= n
			}
		}
	})
	err := c.writeDevices(d.proof(c.manager.cfg.RootID, c.peer, true))
	if err == nil {
		timer := c.closeTimer()
		err = c.conn.CloseWrite()
		timer.Stop()
		if tcp, ok := c.conn.NetConn().(*net.TCPConn); ok && err == nil {
			err = tcp.CloseWrite()
		}
	}
	if err == nil {
		draining.Store(true)
		err = c.conn.SetReadDeadline(time.Now().Add(c.manager.cfg.Timeouts.Drain))
		if err == nil {
			<-done
		}
	}
	// The peer may finish its bounded drain before we finish writing.
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.ENOTCONN) {
		return nil
	}
	// Winsock uses separate codes for aborted, reset and not connected.
	if runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(10053)) || errors.Is(err, syscall.Errno(10054)) || errors.Is(err, syscall.Errno(10057))) {
		return nil
	}
	return err
}

func (c *connection) authorize() (bool, error) {
	m := c.manager
	d := m.snapshot()
	if d.Removed[c.peer] {
		return false, c.notifyRemoval(d)
	}
	if !d.Current[m.id] {
		return false, wire.Membership
	}
	proof := record.GroupProof(m.cfg.GroupID, c.exporter, m.id)
	if err := c.stream.Write(&pb.Packet{Body: &pb.Packet_GroupProof{GroupProof: proof[:]}}); err != nil {
		return false, err
	}
	p, err := c.stream.Read(false)
	if err != nil {
		return false, err
	}
	if p.GetDevices() != nil {
		return false, c.receiveDevices(p, removal)
	}
	if p.GetGroupProof() == nil {
		return false, wire.Protocol
	}
	want := record.GroupProof(m.cfg.GroupID, c.exporter, c.peer)
	if subtle.ConstantTimeCompare(want[:], p.GetGroupProof()) != 1 {
		return false, wire.Group
	}
	if err := c.exchangeProofs(); err != nil {
		return false, err
	}
	return true, c.requireMembers()
}

func (c *connection) exchangeProofs() error {
	m := c.manager
	need := !m.snapshot().Current[c.peer]
	answer := pb.Signal_SIGNAL_MEMBER_OK
	if need {
		answer = pb.Signal_SIGNAL_NEED_ADDS
	} else if err := c.requireMembers(); err != nil {
		return err
	}
	if err := c.stream.Write(signal(answer)); err != nil {
		return err
	}
	p, err := c.stream.Read(false)
	if err != nil {
		return err
	}
	var sent chan error
	switch p.GetSignal() {
	case pb.Signal_SIGNAL_NEED_ADDS:
		// Both peers may be sending a proof larger than the TCP buffers.
		sent = make(chan error, 1)
		c.wg.Go(func() { sent <- c.writeDevices(m.snapshot().proof(m.cfg.RootID, m.id, false)) })
	case pb.Signal_SIGNAL_MEMBER_OK:
	default:
		return wire.Protocol
	}
	if need {
		if err = c.receiveDevices(nil, additions); err != nil {
			return err
		}
		if err = c.requireMembers(); err != nil {
			return err
		}
	}
	if sent != nil {
		if err = <-sent; err != nil {
			return err
		}
	}
	if need {
		if err = c.stream.Write(signal(pb.Signal_SIGNAL_MEMBER_OK)); err != nil {
			return err
		}
	}
	if sent != nil {
		p, err = c.stream.Read(false)
		if err != nil {
			return err
		}
		if p.GetSignal() != pb.Signal_SIGNAL_MEMBER_OK {
			return wire.Protocol
		}
	}
	return nil
}
