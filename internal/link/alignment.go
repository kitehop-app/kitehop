package link

import (
	"time"

	"github.com/kitehop-app/kitehop/internal/wire"
	pb "github.com/kitehop-app/kitehop/proto/kitehop/v1"
)

const (
	response     = -1
	logPage      = -2
	devicePage   = -3
	fileResponse = -4
)

type phase int

const (
	sending phase = iota
	pages
	ack
	finishing
)

// Only the connection loop mutates exchange state. At most one packet is
// handed to the writer; a check can preempt the next page, not a fragment.
type exchange struct {
	*connection
	limits                         Timeouts
	events                         []Event
	writing                        <-chan error
	after                          func()
	control, reports               []*pb.Packet
	reported                       map[ID]bool
	confirming                     []ID
	paused, again                  bool
	stage                          phase
	batch                          []*pb.Record
	startedPause, period, checkDue time.Time
	wait                           map[int]time.Time
	inFlight, expectDevices        bool
}

func (x *exchange) schedule() {
	interval := x.limits.Align
	if !x.client {
		interval = x.limits.Idle
	}
	x.period = time.Now().Add(interval)
}

func (x *exchange) businessNow() time.Time {
	if x.paused {
		return x.startedPause
	}
	return time.Now()
}

func (x *exchange) deadline() time.Time {
	if x.paused {
		return x.checkDue
	}
	due := x.period
	if !x.client && len(x.wait) > 0 {
		due = time.Time{}
	}
	for _, t := range x.wait {
		if due.IsZero() || t.Before(due) {
			due = t
		}
	}
	return due
}

func (x *exchange) expire() error {
	if x.paused {
		return wire.Timeout
	}
	now := time.Now()
	for _, t := range x.wait {
		if !now.Before(t) {
			return wire.Timeout
		}
	}
	x.begin(true)
	return nil
}

func (x *exchange) fragment(v input) {
	if !x.client && x.purpose.Grouped() {
		x.schedule()
	}
	if v.first && v.last {
		return
	}
	until := time.Now().Add(x.limits.Progress)
	if x.paused {
		if !x.checkDue.IsZero() && x.inFlight {
			x.checkDue = until
		}
		return
	}
	if _, ok := x.wait[fileResponse]; ok {
		x.wait[fileResponse] = until
	}
	if _, ok := x.wait[devicePage]; ok {
		x.wait[devicePage] = until
	}
	if x.expectDevices {
		x.wait[response] = until
	}
}

// The human deadline is absolute. The pairing handler may shorten it to
// the remaining lifetime of the local admission window.
func (x *exchange) sent(p *pb.Packet) {
	if p.GetFileRequest() != nil {
		x.wait[fileResponse] = time.Now().Add(x.limits.Progress)
	}
	if x.purpose.Grouped() {
		return
	}
	if x.client && p.GetPairNonce() != nil || !x.client && p.GetPairMatched() != nil {
		x.wait[response] = x.started.Add(x.limits.Human)
	} else {
		x.wait[response] = time.Now().Add(x.limits.Progress)
	}
}

func (x *exchange) begin(request bool) {
	x.paused = true
	x.startedPause = time.Now()
	x.events = append(x.events, Event{Kind: AlignStart})
	x.inFlight = true
	if x.client {
		x.stage = sending
		x.control = devicePages(x.manager.snapshot().rows)
	} else {
		x.stage = pages
		if request {
			x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_CHECK_DEVICES)}
		}
	}
}

func (x *exchange) finish() {
	x.checkDue = time.Time{}
	x.paused = false
	d := time.Since(x.startedPause)
	for k, t := range x.wait {
		x.wait[k] = t.Add(d)
	}
	x.schedule()
	x.events = append(x.events, Event{Kind: AlignEnd})
	x.queueReports()
	if x.again {
		x.again = false
		x.begin(true)
	}
}

func (x *exchange) writeControl() {
	p := x.control[0]
	x.control = x.control[1:]
	if len(x.control) == 0 {
		switch {
		case x.stage == finishing:
			x.after = x.finish
		case p.GetDevices() != nil && x.client:
			x.stage = pages
		case p.GetSignal() != pb.Signal_SIGNAL_CHECK_DEVICES:
			x.stage = ack
		}
		if x.after == nil {
			stage, start := x.stage, x.startedPause
			x.after = func() {
				if x.paused && x.startedPause == start && x.stage == stage && x.checkDue.IsZero() {
					x.checkDue = time.Now().Add(x.limits.Progress)
				}
			}
		}
	}
	x.write(request{packet: p})
}

func (x *exchange) devices(page *pb.DevicePage) error {
	if !x.paused {
		if x.client {
			return wire.Protocol
		}
		x.begin(false)
	}
	if x.stage != pages {
		return wire.Protocol
	}
	// A spontaneous first page supersedes an unsent probe.
	x.control = nil
	x.batch = append(x.batch, page.Records...)
	x.inFlight = true
	if page.GetMore() {
		x.checkDue = time.Now().Add(x.limits.Progress)
		return nil
	}
	x.checkDue = time.Time{}
	if err := x.manager.apply(x.ctx, x.connection, x.batch, full); err != nil {
		return err
	}
	x.batch = nil
	if err := x.requireMembers(); err != nil {
		return err
	}
	x.stage = sending
	if x.client {
		x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_DEVICES_OK)}
	} else {
		x.control = devicePages(x.manager.snapshot().rows)
	}
	return nil
}

func (x *exchange) receive(p *pb.Packet) error {
	if x.purpose.Grouped() {
		switch p.GetSignal() {
		case pb.Signal_SIGNAL_CHECK_DEVICES:
			if !x.client || x.paused && (x.stage == ack || len(x.batch) > 0) {
				return wire.Protocol
			}
			if !x.paused {
				x.begin(true)
			}
			return nil
		case pb.Signal_SIGNAL_DEVICES_OK:
			if !x.paused || x.stage != ack {
				return wire.Protocol
			}
			if err := x.requireMembers(); err != nil {
				return err
			}
			x.checkDue = time.Time{}
			if x.client {
				x.finish()
			} else {
				x.stage = finishing
				x.control = []*pb.Packet{signal(pb.Signal_SIGNAL_DEVICES_OK)}
			}
			return nil
		}
		if d := p.GetDevices(); d != nil {
			return x.devices(d)
		}
		if x.paused {
			if x.stage == ack || len(x.batch) != 0 || !x.client && x.stage == sending {
				return wire.Protocol
			}
			x.inFlight = false
		}
	}
	var key int
	var more bool
	switch {
	case p.GetLogs() != nil:
		key, more = logPage, p.GetLogs().GetMore()
	case p.GetDevices() != nil:
		key, more = devicePage, p.GetDevices().GetMore()
	case p.GetIds() != nil:
		key, more = int(p.GetIds().GetPurpose()), p.GetIds().GetMore()
	}
	if key != 0 {
		if more {
			x.wait[key] = x.businessNow().Add(x.limits.Progress)
		} else {
			delete(x.wait, key)
		}
	}
	if key == int(pb.IdPurpose_IDS_REMOVALS_APPLIED) {
		for _, id := range p.GetIds().RecordIds {
			x.confirming = append(x.confirming, ID(id))
		}
		if !more {
			x.confirm(x.confirming)
			x.confirming = nil
		}
		return nil
	}
	if x.purpose.Grouped() && reserved(p) {
		return wire.Protocol
	}
	switch p.GetBody().(type) {
	case *pb.Packet_FileManifest, *pb.Packet_FileBlock:
		delete(x.wait, fileResponse)
	case *pb.Packet_Signal:
		if p.GetSignal() == pb.Signal_SIGNAL_UNAVAILABLE {
			delete(x.wait, fileResponse)
		}
	}
	if !x.purpose.Grouped() {
		x.expectDevices = p.GetPairResult().GetStatus() == pb.PairStatus_PAIR_COMMITTED || p.GetDevices().GetMore()
		x.wait[response] = time.Now().Add(x.limits.Progress)
		if x.purpose == wire.Pair && (x.client && p.GetPairMatched() != nil || !x.client && p.GetPairNonce() != nil) {
			x.wait[response] = x.started.Add(x.limits.Human)
		}
	}
	x.events = append(x.events, Event{Kind: Packet, Packet: p})
	return nil
}
